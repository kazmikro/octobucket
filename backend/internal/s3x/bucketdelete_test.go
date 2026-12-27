package s3x

import (
	"encoding/json"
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
	"octobucket/backend/internal/provider/hetzner"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// A bucket the provider does not delete because it holds objects, or is
// busy with another operation, is refused with a code the client translates.
func TestDeleteBucketRefusalsHaveCodes(t *testing.T) {
	tests := []struct {
		giveCode   string
		wantDetail string
	}{
		{"BucketNotEmpty", DetailBucketNotEmpty},
		{"OperationAborted", DetailBucketBusy},
	}
	for _, tt := range tests {
		t.Run(tt.giveCode, func(t *testing.T) {
			c := newFakeClientOf(t, &fakeS3{script: []http.HandlerFunc{
				apiError(http.StatusConflict, tt.giveCode, "no"),
			}}, minio.ID)
			e := rpc.AsError(DeleteBucket(t.Context(), c, "b"))
			if e.Kind() != rpc.KindConflict || e.Data.Detail != tt.wantDetail {
				t.Errorf("DeleteBucket() = %v (detail %q), want conflict %q", e, e.Data.Detail, tt.wantDetail)
			}
		})
	}
}

// bucketSite answers HEAD of a bucket with head and a bucket listing with
// listed (or listErr), counting the requests.
type bucketSite struct {
	head    int
	listed  []string
	listErr http.HandlerFunc

	mu       sync.Mutex
	requests []string
}

func (s *bucketSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	if r.Method == http.MethodHead {
		w.WriteHeader(s.head)
		return
	}
	if s.listErr != nil {
		s.listErr(w, r)
		return
	}
	var b strings.Builder
	b.WriteString(`<ListAllMyBucketsResult><Buckets>`)
	for _, name := range s.listed {
		fmt.Fprintf(&b, `<Bucket><Name>%s</Name><CreationDate>2026-01-02T03:04:05.000Z</CreationDate></Bucket>`, name)
	}
	b.WriteString(`</Buckets></ListAllMyBucketsResult>`)
	_, _ = io.WriteString(w, b.String())
}

// "No such bucket" is taken as the bucket being gone only when nothing the
// provider shows contradicts it, and never in the window after its creation
// in which the provider answers so for buckets that exist.
func TestConfirmGone(t *testing.T) {
	const hour = time.Hour
	tests := []struct {
		name         string
		giveProvider string
		giveSite     *bucketSite
		giveAge      time.Duration // 0: unknown
		wantErr      bool
		wantRequests int
	}{
		{name: "gone", giveProvider: minio.ID, giveSite: &bucketSite{head: 404, listed: []string{"other"}},
			wantRequests: 2},
		{name: "HEAD finds it", giveProvider: minio.ID, giveSite: &bucketSite{head: 200},
			wantErr: true, wantRequests: 1},
		{name: "HEAD refused", giveProvider: minio.ID, giveSite: &bucketSite{head: 403},
			wantErr: true, wantRequests: 1},
		{name: "still listed", giveProvider: minio.ID, giveSite: &bucketSite{head: 404, listed: []string{"b"}},
			wantErr: true, wantRequests: 2},
		{name: "listing not allowed", giveProvider: minio.ID,
			giveSite:     &bucketSite{head: 404, listErr: apiError(http.StatusForbidden, "AccessDenied", "no")},
			wantRequests: 2},
		{name: "young bucket", giveProvider: hetzner.ID, giveSite: &bucketSite{head: 404},
			giveAge: 2 * time.Minute, wantErr: true},
		{name: "age unknown where buckets may seem missing", giveProvider: hetzner.ID,
			giveSite: &bucketSite{head: 404}, wantErr: true},
		{name: "old bucket", giveProvider: hetzner.ID, giveSite: &bucketSite{head: 404},
			giveAge: hour, wantRequests: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newServerClient(t, tt.giveSite)
			q := s3kind.QuirksOf(testRegistry(t), tt.giveProvider)
			age := func(string) (time.Duration, bool) { return tt.giveAge, tt.giveAge > 0 }
			err := confirmGone(t.Context(), c, q, "b", age)
			if tt.wantErr {
				if e := rpc.AsError(err); e.Data == nil || e.Data.Detail != DetailBucketGoneUnconfirmed {
					t.Errorf("confirmGone() = %v, want detail %s", err, DetailBucketGoneUnconfirmed)
				}
			} else if err != nil {
				t.Errorf("confirmGone() = %v, want nil", err)
			}
			if got := len(tt.giveSite.requests); got != tt.wantRequests {
				t.Errorf("confirmGone() made %d requests %v, want %d", got, tt.giveSite.requests,
					tt.wantRequests)
			}
		})
	}
}

// bucketsOf returns the buckets of a connection of the provider to h.
func bucketsOf(t *testing.T, h http.Handler, providerID string) source.Buckets {
	t.Helper()
	hs := httptest.NewServer(h)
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
	c, err := m.Create(t.Context(), conn.Input{Name: "a", Provider: providerID,
		Settings: json.RawMessage(fmt.Sprintf(`{"endpoint":%q,"accessKeyId":"AK","region":"fsn1"}`, hs.URL)),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	b, err := r.Buckets(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("Buckets(): %v", err)
	}
	return b
}

// goneSite answers every DeleteBucket with NoSuchBucket, a HEAD of a bucket
// with 404, and lists the buckets listed.
type goneSite struct {
	bucketSite
}

func (s *goneSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		noSuchBucket("The specified bucket does not exist")(w, r)
		return
	}
	s.bucketSite.ServeHTTP(w, r)
}

// bucket.delete reports a bucket gone only when the provider confirms it;
// a bucket it still shows, or one just created where the provider answers
// "no such bucket" for young buckets, may still exist.
func TestDeleteBucketReportsGoneOnlyWhenConfirmed(t *testing.T) {
	tests := []struct {
		name         string
		giveProvider string
		giveListed   []string
		giveCreate   bool
		wantKind     string
		wantDetail   string
	}{
		{name: "gone", giveProvider: minio.ID, wantKind: rpc.KindNotFound,
			wantDetail: DetailBucketNotFound},
		{name: "still listed", giveProvider: minio.ID, giveListed: []string{"bkt"},
			wantKind: rpc.KindConflict, wantDetail: DetailBucketGoneUnconfirmed},
		{name: "just created", giveProvider: hetzner.ID, giveCreate: true,
			wantKind: rpc.KindConflict, wantDetail: DetailBucketGoneUnconfirmed},
	}
	for _, tt := range tests {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s force %v", tt.name, force), func(t *testing.T) {
				site := &goneSite{bucketSite{head: http.StatusNotFound, listed: tt.giveListed}}
				b := bucketsOf(t, site, tt.giveProvider)
				if tt.giveCreate {
					if _, err := b.Create(t.Context(), source.NewBucket{Name: "bkt"}); err != nil {
						t.Fatalf("Create(bkt): %v", err)
					}
				}
				e := rpc.AsError(b.Delete(t.Context(), "bkt", source.DeleteBucketOptions{Force: force}))
				if e.Kind() != tt.wantKind || e.Data.Detail != tt.wantDetail {
					t.Errorf("Delete(bkt) = %v (detail %q), want %s %q", e, e.Data.Detail,
						tt.wantKind, tt.wantDetail)
				}
			})
		}
	}
}

// lifecycleSite stores the lifecycle configuration a PUT sends; afterPut
// answers the GETs after it instead, when set.
type lifecycleSite struct {
	mu       sync.Mutex
	stored   string
	afterPut http.HandlerFunc
}

func (s *lifecycleSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.Method == http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		s.stored = string(b)
	case r.URL.Query().Has("versioning"):
		_, _ = io.WriteString(w, `<VersioningConfiguration/>`)
	case s.stored == "":
		apiError(http.StatusNotFound, "NoSuchLifecycleConfiguration", "none")(w, r)
	case s.afterPut != nil:
		s.afterPut(w, r)
	default:
		_, _ = io.WriteString(w, s.stored)
	}
}

// Rules the provider accepted but does not show when read back are reported
// as unconfirmed, not as scheduled.
func TestScheduleEmptyUnconfirmed(t *testing.T) {
	tests := []struct {
		name         string
		giveAfterPut http.HandlerFunc
		want         []string
	}{
		{name: "stored as sent"},
		{name: "read back fails",
			giveAfterPut: apiError(http.StatusForbidden, "AccessDenied", "no"),
			want:         []string{EmptyUnconfirmed}},
		{name: "rules not shown yet",
			giveAfterPut: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `<LifecycleConfiguration><Rule><ID>other</ID>`+
					`<Status>Enabled</Status><Filter><Prefix>x/</Prefix></Filter>`+
					`<Expiration><Days>9</Days></Expiration></Rule></LifecycleConfiguration>`)
			},
			want: []string{EmptyUnconfirmed}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site := &lifecycleSite{afterPut: tt.giveAfterPut}
			c := newServerClient(t, site)
			q := s3kind.QuirksOf(testRegistry(t), minio.ID)
			got, err := ScheduleEmpty(t.Context(), c, q, "b", time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC))
			if err != nil {
				t.Fatalf("ScheduleEmpty(): %v", err)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("ScheduleEmpty() warnings = %v, want %v", got, tt.want)
			}
		})
	}
}
