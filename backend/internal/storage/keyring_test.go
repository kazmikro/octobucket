package storage_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

// countingStore counts the reads of the keyring.
type countingStore struct {
	creds.Store

	gets atomic.Int64
}

func (s *countingStore) Get(ctx context.Context, scope creds.Scope, name string) (creds.Secret, error) {
	s.gets.Add(1)
	return s.Store.Get(ctx, scope, name)
}

// pathsProvider is the testdir provider with the browser on: a kind
// addressed by paths, as FTP is, without a server.
type pathsProvider struct {
	source.Provider
}

func (p pathsProvider) Matrix() []source.Feature {
	m := p.Provider.Matrix()
	for i, f := range m {
		if f.ID == source.FeatureBrowse {
			m[i] = source.Feature{ID: f.ID, Status: source.StatusSupported}
		}
	}
	return m
}

// One request opens a connection once: a connection with paths reads its
// secrets once however many calls the request makes, one with buckets only
// when its client is not cached yet (again after the connection changed).
// PerCall captures settings and secrets once for the whole operation.
func TestOpenerReadsTheKeyringOncePerRequest(t *testing.T) {
	reg, err := source.NewRegistry([]source.Kind{s3kind.Kind{}, testdir.Kind{}},
		minio.New(), pathsProvider{Provider: testdir.New()})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := reg.SetRuntime(testdir.KindID, testdir.NewRuntime(reg)); err != nil {
		t.Fatalf("SetRuntime(testdir): %v", err)
	}
	store := &countingStore{Store: creds.NewMemory()}
	m, err := conn.Open(t.TempDir(), store, reg)
	if err != nil {
		t.Fatalf("conn.Open: %v", err)
	}
	if err := reg.SetRuntime(s3kind.KindID, s3x.NewRuntime(s3x.NewClients(m, reg))); err != nil {
		t.Fatalf("SetRuntime(s3): %v", err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("abc"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	secret := "secret"
	dir, err := m.Create(t.Context(), conn.Input{Name: "dir", Provider: testdir.ID,
		Settings: json.RawMessage(`{"root":` + jsonString(root) + `}`),
		Secrets:  map[string]*string{testdir.SecretToken: &secret}})
	if err != nil {
		t.Fatalf("Create(testdir): %v", err)
	}
	s3c, err := m.Create(t.Context(), conn.Input{Name: "s3", Provider: minio.ID,
		Settings: json.RawMessage(`{"endpoint":"http://127.0.0.1:1","accessKeyId":"AK"}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(s3): %v", err)
	}
	o := storage.NewOpener(m, reg)
	ctx := t.Context()

	store.gets.Store(0)
	objs, err := o.Objects(ctx, dir.ID, "")
	if err != nil {
		t.Fatalf("Objects(paths): %v", err)
	}
	if _, err := objs.List(ctx, source.ListRequest{}); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := objs.Head(ctx, source.ObjectRef{Key: "a.txt"}, source.ReadOptions{}); err != nil {
		t.Fatalf("Head: %v", err)
	}
	if u, err := storage.Count(ctx, objs, ""); err != nil || u.Objects != 1 {
		t.Fatalf("Count = %+v, %v, want 1 object", u, err)
	}
	if ok, err := storage.Exists(ctx, objs, "a.txt"); err != nil || !ok {
		t.Fatalf("Exists = %v, %v, want true", ok, err)
	}
	if err := objs.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := store.gets.Load(); got != 1 {
		t.Errorf("a request on a connection with paths read the keyring %d times, want 1", got)
	}

	for i, want := range []int64{1, 0} {
		store.gets.Store(0)
		objs, err := o.Objects(ctx, s3c.ID, "b")
		if err != nil {
			t.Fatalf("Objects(buckets): %v", err)
		}
		_ = objs.Close()
		b, err := o.Buckets(ctx, s3c.ID)
		if err != nil {
			t.Fatalf("Buckets: %v", err)
		}
		if err := b.CheckName("bucket-name"); err != nil {
			t.Fatalf("CheckName: %v", err)
		}
		if got := store.gets.Load(); got != want {
			t.Errorf("request %d on a connection with buckets read the keyring %d times, want %d", i+1, got, want)
		}
	}
	// An edit drops the cached client (Registry.Forget): the next request
	// reads the keyring again, once.
	if _, err := m.Update(ctx, s3c.ID, conn.Input{Name: "s3 renamed", Provider: minio.ID,
		Settings: json.RawMessage(`{"endpoint":"http://127.0.0.1:1","accessKeyId":"AK"}`)}); err != nil {
		t.Fatalf("Update(s3): %v", err)
	}
	for i, want := range []int64{1, 0} {
		store.gets.Store(0)
		objs, err := o.Objects(ctx, s3c.ID, "b")
		if err != nil {
			t.Fatalf("Objects(buckets) after the edit: %v", err)
		}
		_ = objs.Close()
		if got := store.gets.Load(); got != want {
			t.Errorf("request %d after the edit read the keyring %d times, want %d", i+1, got, want)
		}
	}
	store.gets.Store(0)
	pc, err := o.PerCall(ctx, dir.ID)
	if err != nil {
		t.Fatalf("PerCall(paths): %v", err)
	}
	perCall, err := pc.Objects(ctx, "")
	if err != nil {
		t.Fatalf("PerCall(paths).Objects: %v", err)
	}
	for range 2 {
		if _, err := perCall.Head(ctx, source.ObjectRef{Key: "a.txt"}, source.ReadOptions{}); err != nil {
			t.Fatalf("Head: %v", err)
		}
	}
	_ = perCall.Close()
	if got := store.gets.Load(); got != 1 {
		t.Errorf("PerCall on a connection with paths read the keyring %d times, want 1 (a pinned target)", got)
	}
	store.gets.Store(0)
	pc, err = o.PerCall(ctx, s3c.ID)
	if err != nil {
		t.Fatalf("PerCall(buckets): %v", err)
	}
	if _, err := pc.Objects(ctx, "b"); err != nil {
		t.Fatalf("PerCall(buckets).Objects: %v", err)
	}
	if got := store.gets.Load(); got != 1 {
		t.Errorf("PerCall on a connection with buckets and a cached client read the keyring %d times, want 1", got)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
