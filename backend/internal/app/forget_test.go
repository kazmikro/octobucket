package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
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

// An edit of a connection drops both what the core caches of it (the
// profiles of its buckets) and what its runtime caches (the S3 client,
// through Registry.Forget): the next profile asks the server again on a
// client built anew.
func TestEditForgetsClientsAndProfiles(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fakeS3{}.ServeHTTP(w, r)
	}))
	defer srv.Close()
	reg := builtin.Registry()
	store := &countingStore{Store: creds.NewMemory()}
	m, err := conn.Open(t.TempDir(), store, reg)
	if err != nil {
		t.Fatalf("conn.Open: %v", err)
	}
	if err := reg.Start(source.Env{Conns: m}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	a := &App{providers: reg, conns: m, profiles: make(map[string][]source.Feature)}
	secret := "s"
	settings := json.RawMessage(`{"endpoint":"` + srv.URL + `","accessKeyId":"AK","pathStyle":true}`)
	c, err := m.Create(t.Context(), conn.Input{Name: "s3", Provider: minio.ID, Settings: settings,
		Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	profile := func(step string, wantGets int64, wantRequests bool) {
		t.Helper()
		store.gets.Store(0)
		hits.Store(0)
		if _, err := a.connectionProfile(t.Context(), profileParams{ConnID: c.ID, Bucket: "b"}); err != nil {
			t.Fatalf("%s: connectionProfile: %v", step, err)
		}
		if got := store.gets.Load(); got != wantGets {
			t.Errorf("%s: the profile read the keyring %d times, want %d", step, got, wantGets)
		}
		if got := hits.Load() > 0; got != wantRequests {
			t.Errorf("%s: the profile asked the server = %v, want %v", step, got, wantRequests)
		}
	}
	profile("first", 1, true)
	profile("cached", 0, false)
	if _, err := a.updateConnection(t.Context(), updateParams{ID: c.ID,
		Input: conn.Input{Name: "renamed", Provider: minio.ID, Settings: settings}}); err != nil {
		t.Fatalf("updateConnection: %v", err)
	}
	profile("after the edit", 1, true)
}
