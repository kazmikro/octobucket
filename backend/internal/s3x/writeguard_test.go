package s3x

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

const emptyingRules = `<LifecycleConfiguration><Rule><ID>octobucket-empty-2026-11-19</ID>` +
	`<Status>Enabled</Status><Filter><Prefix></Prefix></Filter><Expiration><Days>1</Days></Expiration>` +
	`</Rule></LifecycleConfiguration>`

// disabledEmptyingRules is the emptying rule turned off in the Lifecycle
// tab: it deletes nothing.
var disabledEmptyingRules = strings.Replace(emptyingRules, "Enabled", "Disabled", 1)

// lifecycleServer is a fake S3 bucket that keeps a lifecycle configuration
// (or answers its requests with failStatus/failCode) and counts the reads.
type lifecycleServer struct {
	mu         sync.Mutex
	rules      string // "" = none configured
	failStatus int
	failCode   string
	reads      int
}

func (s *lifecycleServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	switch {
	case q.Has("lifecycle") && s.failStatus != 0:
		if r.Method == http.MethodGet {
			s.reads++
		}
		s3Error(w, s.failStatus, s.failCode)
	case q.Has("lifecycle") && r.Method == http.MethodGet:
		s.reads++
		if s.rules == "" {
			s3Error(w, http.StatusNotFound, "NoSuchLifecycleConfiguration")
			return
		}
		fmt.Fprint(w, s.rules)
	case q.Has("lifecycle") && r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		s.rules = string(body)
	case q.Has("lifecycle") && r.Method == http.MethodDelete:
		s.rules = ""
		w.WriteHeader(http.StatusNoContent)
	case q.Has("versioning"):
		fmt.Fprint(w, `<VersioningConfiguration/>`)
	case q.Has("object-lock"):
		s3Error(w, http.StatusNotFound, "ObjectLockConfigurationNotFoundError")
	default:
		s3Error(w, http.StatusNotImplemented, "NotImplemented")
	}
}

func (s *lifecycleServer) set(fn func(s *lifecycleServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

func (s *lifecycleServer) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func s3Error(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, `<Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
}

func refusedDetail(err error) (string, map[string]any) {
	var r *source.WritesRefusedError
	if !errors.As(err, &r) {
		return "", nil
	}
	return r.Err.Data.Detail, r.Err.Data.Params
}

// What a failed read of the rules means is decided per class of answer:
// no rules or no lifecycle API allow, denied reading allows, an answer that
// the write would get as well refuses with it, and anything that may pass
// refuses as unchecked.
func TestCheckWrites(t *testing.T) {
	tests := []struct {
		name          string
		giveRules     string
		giveStatus    int
		giveCode      string
		wantDetail    string
		wantErr       bool
		wantErrKind   string
		wantErrDetail string
	}{
		{name: "emptying", giveRules: emptyingRules, wantDetail: DetailBucketEmptying},
		{name: "emptying rule disabled", giveRules: disabledEmptyingRules},
		{name: "other rules", giveRules: `<LifecycleConfiguration><Rule><ID>logs</ID>` +
			`<Status>Enabled</Status><Filter><Prefix>logs/</Prefix></Filter>` +
			`<Expiration><Days>30</Days></Expiration></Rule></LifecycleConfiguration>`},
		{name: "no rules"},
		{name: "lifecycle denied", giveStatus: http.StatusForbidden, giveCode: "AccessDenied"},
		{name: "no lifecycle", giveStatus: http.StatusNotImplemented, giveCode: "NotImplemented"},
		{name: "lifecycle not routed", giveStatus: http.StatusBadRequest, giveCode: "InvalidRequest"},
		{name: "lifecycle method not allowed", giveStatus: http.StatusMethodNotAllowed,
			giveCode: "MethodNotAllowed"},
		{name: "lifecycle read as a key", giveStatus: http.StatusNotFound, giveCode: "NoSuchKey"},
		{name: "server error", giveStatus: http.StatusInternalServerError, giveCode: "InternalError",
			wantErr: true, wantErrKind: rpc.KindInternal, wantErrDetail: DetailEmptyingUnchecked},
		{name: "throttled", giveStatus: http.StatusServiceUnavailable, giveCode: "SlowDown",
			wantErr: true, wantErrDetail: DetailEmptyingUnchecked},
		{name: "conflicting operation", giveStatus: http.StatusConflict, giveCode: "OperationAborted",
			wantErr: true, wantErrKind: rpc.KindConflict, wantErrDetail: DetailEmptyingUnchecked},
		{name: "no such bucket", giveStatus: http.StatusNotFound, giveCode: "NoSuchBucket",
			wantErr: true, wantErrKind: rpc.KindNotFound, wantErrDetail: DetailBucketNotFound},
		{name: "bad credentials", giveStatus: http.StatusForbidden, giveCode: "InvalidAccessKeyId",
			wantErr: true, wantErrKind: rpc.KindAuth, wantErrDetail: "InvalidAccessKeyId"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := &lifecycleServer{rules: tt.giveRules, failStatus: tt.giveStatus, failCode: tt.giveCode}
			o := &objects{c: newServerClient(t, srv), connID: "c", bucket: "b",
				emptying: newEmptyingCache(time.Now)}
			err := o.CheckWrites(t.Context())
			detail, params := refusedDetail(err)
			switch {
			case tt.wantDetail != "":
				if detail != tt.wantDetail || params["since"] != "2026-11-19" ||
					params["expected"] != "2026-11-22" {
					t.Errorf("CheckWrites() = %v (params %v), want refusal %s since 2026-11-19, "+
						"expected 2026-11-22", err, params, tt.wantDetail)
				}
				if rpc.AsError(err).Kind() != rpc.KindConflict {
					t.Errorf("CheckWrites() kind = %s, want %s", rpc.AsError(err).Kind(), rpc.KindConflict)
				}
			case tt.wantErr:
				e := rpc.AsError(err)
				if err == nil || detail != "" || e.Data.Detail != tt.wantErrDetail ||
					(tt.wantErrKind != "" && e.Kind() != tt.wantErrKind) {
					t.Errorf("CheckWrites() = %v (kind %s, detail %s), want an error that is no "+
						"refusal, kind %s, detail %s", err, e.Kind(), e.Data.Detail, tt.wantErrKind,
						tt.wantErrDetail)
				}
				if tt.wantErrDetail == DetailEmptyingUnchecked && !strings.Contains(fmt.Sprint(e.Data.Params["reason"]), tt.giveCode) {
					t.Errorf("CheckWrites() params = %v, want the reason %s", e.Data.Params, tt.giveCode)
				}
			case err != nil:
				t.Errorf("CheckWrites() = %v, want nil", err)
			}
		})
	}
}

// The state is read once per minute; what the server says later is seen
// only after that, unless it was forgotten.
func TestCheckWritesCachesTheState(t *testing.T) {
	srv := &lifecycleServer{rules: emptyingRules}
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	cache := newEmptyingCache(func() time.Time { return now })
	o := &objects{c: newServerClient(t, srv), connID: "c", bucket: "b", emptying: cache}
	check := func(wantRefused bool, wantReads int) {
		t.Helper()
		err := o.CheckWrites(t.Context())
		if detail, _ := refusedDetail(err); (detail == DetailBucketEmptying) != wantRefused ||
			!wantRefused && err != nil {
			t.Errorf("CheckWrites() = %v, want refused %t", err, wantRefused)
		}
		if got := srv.readCount(); got != wantReads {
			t.Errorf("lifecycle reads = %d, want %d", got, wantReads)
		}
	}
	check(true, 1)
	check(true, 1)

	srv.set(func(s *lifecycleServer) { s.rules = "" })
	now = now.Add(emptyingTTL - time.Second)
	check(true, 1)
	now = now.Add(time.Second)
	check(false, 2)

	srv.set(func(s *lifecycleServer) { s.rules = emptyingRules })
	cache.forget("other", "")
	cache.forget("c", "other")
	check(false, 2)
	cache.forget("c", "b")
	check(true, 3)
	cache.forget("c", "")
	check(true, 4)
}

// A read that began before a forget must not store what it read.
func TestEmptyingCacheDropsReadsOlderThanAForget(t *testing.T) {
	cache := newEmptyingCache(time.Now)
	k := bucketKey{connID: "c", bucket: "b"}
	_, gen, _ := cache.lookup(k)
	cache.forget("c", "b")
	cache.store(k, gen, emptying{since: "2026-11-19"})
	if st, _, ok := cache.lookup(k); ok {
		t.Errorf("lookup() = %+v, want nothing after a forget", st)
	}
}

// What changes the rules through the runtime, deletes the bucket or edits
// the connection is seen by the next check at once.
func TestCheckWritesSeesChangesThroughTheRuntime(t *testing.T) {
	srv := &lifecycleServer{rules: emptyingRules}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	reg := testRegistry(t)
	m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
	if err != nil {
		t.Fatalf("conn.Open(): %v", err)
	}
	if err := reg.Start(source.Env{Conns: m}); err != nil {
		t.Fatalf("Start(): %v", err)
	}
	rt, _ := reg.Runtime(s3kind.KindID)
	r, ok := rt.(Runtime)
	if !ok {
		t.Fatalf("Runtime(%s) = %T, want the S3 runtime", s3kind.KindID, rt)
	}
	secret := "s"
	input := conn.Input{Name: "a", Provider: minio.ID,
		Settings: json.RawMessage(fmt.Sprintf(`{"endpoint":%q,"accessKeyId":"AK"}`, hs.URL)),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}}
	c, err := m.Create(t.Context(), input)
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	ref := bucketRef{ConnID: c.ID, Bucket: "b"}
	client, err := r.clients.ForBucket(t.Context(), c.ID, "b")
	if err != nil {
		t.Fatalf("ForBucket(): %v", err)
	}
	refused := func() bool {
		t.Helper()
		b, err := r.Buckets(t.Context(), c.ID)
		if err != nil {
			t.Fatalf("Buckets(): %v", err)
		}
		objs, err := b.Objects(t.Context(), "b")
		if err != nil {
			t.Fatalf("Objects(): %v", err)
		}
		err = source.CheckWrites(t.Context(), objs)
		detail, _ := refusedDetail(err)
		if err != nil && detail == "" {
			t.Fatalf("CheckWrites() = %v", err)
		}
		return detail == DetailBucketEmptying
	}

	if !refused() {
		t.Fatal("CheckWrites() allowed writes into a bucket being emptied")
	}
	if _, err := r.cancelEmpty(t.Context(), client, ref); err != nil {
		t.Fatalf("cancelEmpty(): %v", err)
	}
	if refused() {
		t.Error("CheckWrites() after cancelEmpty still refuses")
	}
	if _, err := r.scheduleEmpty(t.Context(), client, ref); err != nil {
		t.Fatalf("scheduleEmpty(): %v", err)
	}
	if !refused() {
		t.Error("CheckWrites() after scheduleEmpty allows writes")
	}
	if _, err := r.deleteLifecycle(t.Context(), client, ref); err != nil {
		t.Fatalf("deleteLifecycle(): %v", err)
	}
	if refused() {
		t.Error("CheckWrites() after deleteLifecycle still refuses")
	}

	// Changed elsewhere: seen after the connection was edited.
	srv.set(func(s *lifecycleServer) { s.rules = emptyingRules })
	if refused() {
		t.Fatal("CheckWrites() did not keep the state it read")
	}
	if _, err := m.Update(t.Context(), c.ID, input); err != nil {
		t.Fatalf("Update(): %v", err)
	}
	if !refused() {
		t.Error("CheckWrites() after an edit of the connection allows writes")
	}

	// Even a delete of the bucket that failed may have changed it.
	srv.set(func(s *lifecycleServer) { s.rules = "" })
	b, err := r.Buckets(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("Buckets(): %v", err)
	}
	if err := b.Delete(t.Context(), "b", source.DeleteBucketOptions{}); err == nil {
		t.Fatal("Delete() = nil, want the error of the fake server")
	}
	if refused() {
		t.Error("CheckWrites() after deleting the bucket still refuses")
	}
}

func TestBucketInfoReportsEmptyingWhenVersioningIsDenied(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Has("versioning"), q.Has("object-lock"):
			s3Error(w, http.StatusForbidden, "AccessDenied")
		case q.Has("lifecycle"):
			fmt.Fprint(w, emptyingRules)
		default:
			s3Error(w, http.StatusNotImplemented, "NotImplemented")
		}
	})
	info, err := GetBucketInfo(t.Context(), newServerClient(t, h), "b", EmptyingByRules)
	if err != nil {
		t.Fatalf("GetBucketInfo() = %v", err)
	}
	if info.EmptySince != "2026-11-19" || info.EmptyExpected != "2026-11-22" {
		t.Errorf("GetBucketInfo() emptying = %q, %q; want 2026-11-19, 2026-11-22",
			info.EmptySince, info.EmptyExpected)
	}
	if r := info.WritesRefused; r == nil || r.Reason != DetailBucketEmptying ||
		r.Params["since"] != "2026-11-19" || r.Params["expected"] != "2026-11-22" {
		t.Errorf("GetBucketInfo() writesRefused = %+v, want %s with since and expected",
			r, DetailBucketEmptying)
	}
	want := []string{InfoVersioning, InfoObjectLock}
	if fmt.Sprint(info.Unreadable) != fmt.Sprint(want) {
		t.Errorf("GetBucketInfo() unreadable = %v, want %v", info.Unreadable, want)
	}
}

func TestBucketInfoTellsUnreadableEmptying(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Has("versioning"):
			fmt.Fprint(w, `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
		case q.Has("object-lock"):
			s3Error(w, http.StatusNotFound, "ObjectLockConfigurationNotFoundError")
		case q.Has("lifecycle"):
			s3Error(w, http.StatusForbidden, "AccessDenied")
		default:
			s3Error(w, http.StatusNotImplemented, "NotImplemented")
		}
	})
	info, err := GetBucketInfo(t.Context(), newServerClient(t, h), "b", EmptyingByRules)
	if err != nil {
		t.Fatalf("GetBucketInfo() = %v", err)
	}
	if info.Versioning != "Enabled" || info.EmptySince != "" ||
		fmt.Sprint(info.Unreadable) != fmt.Sprint([]string{InfoEmptying}) {
		t.Errorf("GetBucketInfo() = %+v, want versioning Enabled and emptying unreadable", info)
	}
}

func TestBucketInfoFailsForAMissingBucket(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s3Error(w, http.StatusNotFound, "NoSuchBucket")
	})
	_, err := GetBucketInfo(t.Context(), newServerClient(t, h), "b", EmptyingByRules)
	if rpc.AsError(err).Kind() != rpc.KindNotFound {
		t.Errorf("GetBucketInfo() = %v, want kind %s", err, rpc.KindNotFound)
	}
}

// Stopping the emptying removes the managed rules also when they were
// disabled.
func TestCancelEmptyRemovesADisabledRule(t *testing.T) {
	srv := &lifecycleServer{rules: disabledEmptyingRules}
	if err := CancelEmpty(t.Context(), newServerClient(t, srv), "b"); err != nil {
		t.Fatalf("CancelEmpty() = %v", err)
	}
	srv.set(func(s *lifecycleServer) {
		if s.rules != "" {
			t.Errorf("rules after CancelEmpty() = %s, want none", s.rules)
		}
	})
}
