package encryption

import (
	"bytes"
	"context"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// fakeBucket answers HEAD like a server: an object is plain, SSE-S3, or
// under one customer key.
type fakeBucket struct {
	mu      sync.Mutex
	plain   map[string]bool
	sseS3   map[string]bool
	withKey map[string]source.CustomerKey
	heads   int
}

func (b *fakeBucket) head(
	_ context.Context, _, _ string, ref source.ObjectRef, key *source.CustomerKey,
) (source.ObjectInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.heads++
	info := source.ObjectInfo{Key: ref.Key, ETag: "etag-" + ref.Key}
	want, encrypted := b.withKey[ref.Key]
	switch {
	case encrypted && key == nil:
		return info, rpc.Errorf(rpc.KindKeyRequired, "key needed")
	case encrypted && *key != want:
		return info, rpc.Errorf(rpc.KindKeyMismatch, "wrong key")
	case encrypted:
		info.Encryption.Mode = source.EncryptionCustomerKey
	case b.sseS3[ref.Key]:
		info.Encryption.Mode = source.EncryptionServerKey
	case b.plain[ref.Key]:
		info.Encryption.Mode = source.EncryptionNotDetected
	default:
		return info, rpc.Errorf(rpc.KindNotFound, "no such key")
	}
	return info, nil
}

type fixture struct {
	checker *Checker
	vault   *keys.Vault
	bucket  *fakeBucket
	keyA    string // id of the key "doc-a" is stored under
	keyB    string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	cat, err := catalog.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("catalog.Open(): %v", err)
	}
	t.Cleanup(func() { cat.Close() })
	vault, err := keys.Open(dir, creds.NewMemory())
	if err != nil {
		t.Fatalf("keys.Open(): %v", err)
	}
	imp := func(name string, seed byte) (string, source.CustomerKey) {
		raw := bytes.Repeat([]byte{seed}, source.CustomerKeySize)
		k, err := vault.Import(t.Context(), name, creds.NewSecret(hex.EncodeToString(raw)))
		if err != nil {
			t.Fatalf("Import(%s): %v", name, err)
		}
		ck, _ := source.NewCustomerKey(raw)
		return k.ID, ck
	}
	idA, keyA := imp("a", 1)
	idB, _ := imp("b", 2)
	b := &fakeBucket{
		plain:   map[string]bool{"plain": true},
		sseS3:   map[string]bool{"managed": true},
		withKey: map[string]source.CustomerKey{"doc-a": keyA},
	}
	return fixture{
		checker: NewChecker(cat, vault, b.head), vault: vault, bucket: b, keyA: idA, keyB: idB,
	}
}

func listed(key string) Object {
	return Object{Key: key, ETag: "etag-" + key, Modified: time.Unix(1700000000, 0)}
}

// check returns the mode per key and how many requests it took.
func (f fixture) check(t *testing.T, objs ...Object) (map[string]string, int) {
	t.Helper()
	res, requests, err := f.checker.Check(t.Context(), "c", "b", objs, false, 4)
	if err != nil {
		t.Fatalf("Check(): %v", err)
	}
	modes := make(map[string]string, len(res))
	for _, r := range res {
		switch {
		case r.Error != nil:
			modes[r.Key] = "error:" + r.Error.Kind()
		default:
			modes[r.Key] = r.Encryption.Mode
		}
	}
	return modes, requests
}

func TestCheckAsksOnceAndThenAnswersFromTheCatalog(t *testing.T) {
	f := newFixture(t)
	objs := []Object{listed("plain"), listed("managed"), listed("doc-a"), listed("gone")}

	modes, requests := f.check(t, objs...)
	want := map[string]string{
		"plain": source.EncryptionNotDetected, "managed": source.EncryptionServerKey,
		"doc-a": source.EncryptionNoKey, "gone": "error:" + rpc.KindNotFound,
	}
	for key, mode := range want {
		if modes[key] != mode {
			t.Errorf("Check() %s = %q, want %q", key, modes[key], mode)
		}
	}
	if requests != 4 {
		t.Errorf("first Check() made %d requests, want 4 (no key to try for doc-a)", requests)
	}

	_, requests = f.check(t, objs...)
	if requests != 1 {
		t.Errorf("second Check() made %d requests, want 1 (only the failed object again)", requests)
	}
}

func TestCheckTriesOnlyTheKeyOfTheChain(t *testing.T) {
	f := newFixture(t)
	setDefault := func(keyID string) {
		t.Helper()
		if err := f.vault.SetDefault(keys.Default{ConnID: "c", Bucket: "b", KeyID: keyID}); err != nil {
			t.Fatalf("SetDefault(%s): %v", keyID, err)
		}
	}

	setDefault(f.keyB)
	modes, requests := f.check(t, listed("doc-a"))
	if modes["doc-a"] != source.EncryptionKeyMismatch || requests != 2 {
		t.Fatalf("Check(wrong default key) = %q after %d requests, want %q after 2",
			modes["doc-a"], requests, source.EncryptionKeyMismatch)
	}
	if _, requests = f.check(t, listed("doc-a")); requests != 0 {
		t.Errorf("Check() again made %d requests, want 0: the mismatch is remembered", requests)
	}

	// Another key to try makes the remembered answer worth another look.
	setDefault(f.keyA)
	modes, requests = f.check(t, listed("doc-a"))
	if modes["doc-a"] != source.EncryptionCustomerKey || requests != 2 {
		t.Fatalf("Check(right default key) = %q after %d requests, want %q after 2",
			modes["doc-a"], requests, source.EncryptionCustomerKey)
	}
	if _, requests = f.check(t, listed("doc-a")); requests != 0 {
		t.Errorf("Check() again made %d requests, want 0: the verified object is remembered", requests)
	}
}

func TestCheckNoticesARewrittenObject(t *testing.T) {
	f := newFixture(t)
	f.check(t, listed("plain"))

	rewritten := listed("plain")
	rewritten.Modified = rewritten.Modified.Add(time.Minute)
	if _, requests := f.check(t, rewritten); requests != 1 {
		t.Errorf("Check(new modification time) made %d requests, want 1", requests)
	}
	if _, requests := f.check(t, rewritten); requests != 0 {
		t.Errorf("Check(unchanged since) made %d requests, want 0", requests)
	}
}

func TestVerifyRemembersTheChosenKey(t *testing.T) {
	f := newFixture(t)
	ref := catalog.Ref{Key: "doc-a"}

	_, err := f.checker.Verify(t.Context(), "c", "b", ref, f.keyB, true)
	if rpc.AsError(err).Kind() != rpc.KindKeyMismatch {
		t.Fatalf("Verify(wrong key) = %v, want kind %s", err, rpc.KindKeyMismatch)
	}
	if got := f.checker.ReadKey(t.Context(), "c", "b", ref); got != "" {
		t.Errorf("ReadKey() = %q after a key that did not fit, want none", got)
	}

	enc, err := f.checker.Verify(t.Context(), "c", "b", ref, f.keyA, true)
	if err != nil {
		t.Fatalf("Verify(right key): %v", err)
	}
	if enc.Mode != source.EncryptionCustomerKey || enc.KeyID != f.keyA {
		t.Errorf("Verify(right key) = %+v, want mode %q, key %s", enc, source.EncryptionCustomerKey, f.keyA)
	}
	if got := f.checker.ReadKey(t.Context(), "c", "b", ref); got != f.keyA {
		t.Errorf("ReadKey() = %q, want the remembered key %q", got, f.keyA)
	}
	// The listing later shows the object: answered without a request.
	modes, requests := f.check(t, listed("doc-a"))
	if modes["doc-a"] != source.EncryptionCustomerKey || requests != 0 {
		t.Errorf("Check() after Verify = %q after %d requests, want %q after 0",
			modes["doc-a"], requests, source.EncryptionCustomerKey)
	}
}

// listing returns a ListFunc over keys, two per page.
func listing(keys *[]string) ListFunc {
	return func(_ context.Context, _, _, _ string, page func([]Object) error) error {
		all := *keys
		for len(all) > 0 {
			n := min(2, len(all))
			objs := make([]Object, 0, n)
			for _, k := range all[:n] {
				objs = append(objs, listed(k))
			}
			if err := page(objs); err != nil {
				return err
			}
			all = all[n:]
		}
		return nil
	}
}

// run starts a scan and returns its final state.
func run(t *testing.T, s *Scanner, kind string, sampleSize int) Scan {
	t.Helper()
	_, err := s.Start(Request{ConnID: "c", Bucket: "b", Prefix: "", Kind: kind, SampleSize: sampleSize})
	if err != nil {
		t.Fatalf("Start(%s): %v", kind, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if sc := s.List()[0]; sc.State != StateRunning {
			return sc
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the %s scan did not finish in 10 s", kind)
	return Scan{}
}

func TestFullScanCountsRemembersAndPrunes(t *testing.T) {
	f := newFixture(t)
	keys := []string{"doc-a", "gone", "managed", "plain"}
	s := NewScanner(f.checker, listing(&keys), nil)
	t.Cleanup(s.Shutdown)

	sc := run(t, s, KindFull, 0)
	if sc.State != StateDone || sc.Listed != 4 || sc.Checked != 3 || sc.Failed != 1 {
		t.Fatalf("first full scan = %+v, want done, 4 listed, 3 checked, 1 failed", sc)
	}
	want := map[string]int{source.EncryptionNoKey: 1, source.EncryptionServerKey: 1, source.EncryptionNotDetected: 1}
	for mode, n := range want {
		if sc.Counts[mode] != n {
			t.Errorf("full scan Counts[%s] = %d, want %d", mode, sc.Counts[mode], n)
		}
	}

	// Again: only the object that failed costs a request.
	if sc = run(t, s, KindFull, 0); sc.Requests != 1 || sc.Cached != 3 {
		t.Errorf("second full scan: %d requests, %d cached; want 1 and 3", sc.Requests, sc.Cached)
	}

	// An object that left the listing leaves the catalog.
	keys = []string{"doc-a", "plain"}
	run(t, s, KindFull, 0)
	sum, err := f.checker.Summary(t.Context(), "c", "b", "")
	if err != nil {
		t.Fatalf("Summary(): %v", err)
	}
	if sum[source.EncryptionServerKey] != 0 || sum[source.EncryptionNotDetected] != 1 {
		t.Errorf("Summary() after the object disappeared = %v, want no %s and one %s",
			sum, source.EncryptionServerKey, source.EncryptionNotDetected)
	}
}

func TestSampleScanExaminesOnlyTheSample(t *testing.T) {
	f := newFixture(t)
	var keys []string
	for i := range 50 {
		k := "p" + string(rune('A'+i%26)) + string(rune('a'+i/26))
		keys = append(keys, k)
		f.bucket.plain[k] = true
	}
	s := NewScanner(f.checker, listing(&keys), nil)
	t.Cleanup(s.Shutdown)

	sc := run(t, s, KindSample, 10)
	if sc.State != StateDone || sc.Listed != 50 || sc.Selected != 10 || sc.Checked != 10 {
		t.Fatalf("sample scan = %+v, want done, 50 listed, 10 selected, 10 checked", sc)
	}
	if sc.Requests != 10 || f.bucket.heads != 10 {
		t.Errorf("sample scan made %d requests (%d on the server), want 10", sc.Requests, f.bucket.heads)
	}
}

func TestScanCancelKeepsWhatItFound(t *testing.T) {
	f := newFixture(t)
	started := make(chan struct{})
	blocked := func(ctx context.Context, connID, bucket, prefix string, page func([]Object) error) error {
		if err := page([]Object{listed("managed")}); err != nil {
			return err
		}
		close(started)
		<-ctx.Done() // the listing hangs until the scan is canceled
		return ctx.Err()
	}
	s := NewScanner(f.checker, blocked, nil)
	t.Cleanup(s.Shutdown)
	sc, err := s.Start(Request{ConnID: "c", Bucket: "b", Kind: KindFull})
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	if _, err := s.Start(Request{ConnID: "c", Bucket: "b", Kind: KindFull}); rpc.AsError(err).Kind() != rpc.KindConflict {
		t.Errorf("Start(same prefix again) = %v, want kind %s", err, rpc.KindConflict)
	}
	<-started
	if err := s.Cancel(sc.ID); err != nil {
		t.Fatalf("Cancel(): %v", err)
	}
	s.Shutdown()
	if got := s.List()[0]; got.State != StateCanceled || got.Checked != 1 {
		t.Fatalf("canceled scan = %+v, want canceled with 1 checked", got)
	}
	sum, _ := f.checker.Summary(t.Context(), "c", "b", "")
	if sum[source.EncryptionServerKey] != 1 {
		t.Errorf("Summary() after the cancel = %v, want the %s found before it", sum, source.EncryptionServerKey)
	}
}

func TestWritesReplaceReadKeyAndKeepVersionKeys(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	r := catalog.Ref{Key: "mixed"}
	for _, version := range []struct{ id, key string }{{"v1", f.keyA}, {"v2", f.keyB}, {"v3", ""}} {
		v := catalog.Ref{Key: r.Key, VersionID: version.id}
		if err := f.checker.NoteUpload(ctx, "c", "b", v, "tag", version.key, false); err != nil {
			t.Fatal(err)
		}
		for _, ref := range []catalog.Ref{v, r} {
			if got := f.checker.ReadKey(ctx, "c", "b", ref); got != version.key {
				t.Errorf("ReadKey(%+v) = %q, want %q", ref, got, version.key)
			}
		}
		if got := f.checker.ReadKey(ctx, "c", "b", catalog.Ref{Key: r.Key, VersionID: "v1"}); got != f.keyA {
			t.Fatal("old version lost its key")
		}
	}
}

// A keyed write the storage kept without the key is known as plain, and no
// key is remembered that a read would try.
func TestWriteStoredWithoutKeyIsPlain(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	for _, version := range []string{"", "v1"} {
		r := catalog.Ref{Key: "dir/", VersionID: version}
		if err := f.checker.NoteUpload(ctx, "c", "b", r, "old", f.keyA, false); err != nil {
			t.Fatal(err)
		}
		if err := f.checker.NoteUpload(ctx, "c", "b", r, "empty", f.keyA, true); err != nil {
			t.Fatal(err)
		}
		for _, ref := range []catalog.Ref{r, {Key: r.Key}} {
			if got := f.checker.ReadKey(ctx, "c", "b", ref); got != "" {
				t.Errorf("ReadKey(%+v) = %q, want none", ref, got)
			}
		}
		known, err := f.checker.Known(ctx, "c", "b", []Object{{Key: r.Key, VersionID: version, ETag: "empty"}})
		if err != nil {
			t.Fatal(err)
		}
		got := known[r]
		if got.Mode != source.EncryptionNotDetected || got.KeyID != "" {
			t.Errorf("Known(%+v) = %+v, want %s without a key", r, got, source.EncryptionNotDetected)
		}
	}
}
