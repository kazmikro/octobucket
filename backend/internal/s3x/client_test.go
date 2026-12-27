package s3x

import (
	"encoding/json"
	"errors"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// An edit that lands while a client is being built must not leave the client
// with the old settings in the cache: the edit reaches the clients of the
// runtime the registry started (Registry.Forget).
func TestClientBuiltDuringEditIsNotCached(t *testing.T) {
	reg := testRegistry(t)
	m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
	if err != nil {
		t.Fatalf("conn.Open(): %v", err)
	}
	if err := reg.Start(source.Env{Conns: m}); err != nil {
		t.Fatalf("Start(): %v", err)
	}
	rt, _ := reg.Runtime(s3kind.KindID)
	s3rt, ok := rt.(Runtime)
	if !ok {
		t.Fatalf("Runtime(%s) = %T, want the S3 runtime", s3kind.KindID, rt)
	}
	secret := "s"
	c, err := m.Create(t.Context(), conn.Input{Name: "a", Provider: minio.ID,
		Settings:     json.RawMessage(`{"endpoint":"http://old.example:9000","accessKeyId":"AK"}`),
		Secrets:      map[string]*string{s3kind.SecretAccessKey: &secret},
		Acknowledged: []string{s3kind.WarningPlainHTTP}})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	cl := s3rt.clients
	cl.afterLoad = func() {
		cl.afterLoad = nil
		edit := conn.Input{Name: "a", Provider: minio.ID,
			Settings:     json.RawMessage(`{"endpoint":"http://new.example:9000","accessKeyId":"AK"}`),
			Acknowledged: []string{s3kind.WarningPlainHTTP}}
		if _, err := m.Update(t.Context(), c.ID, edit); err != nil {
			t.Fatalf("Update(): %v", err)
		}
	}
	stale, _, err := cl.For(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("For() during the edit: %v", err)
	}
	fresh, _, err := cl.For(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("For() after the edit: %v", err)
	}
	if fresh == stale {
		t.Fatal("For() after the edit returned the cached client built from the old settings")
	}
	if got := *fresh.Options().BaseEndpoint; got != "http://new.example:9000" {
		t.Errorf("For() BaseEndpoint = %s, want %s", got, "http://new.example:9000")
	}
	if again, _, _ := cl.For(t.Context(), c.ID); again != fresh {
		t.Error("For() again built a new client, want the cached one")
	}
}

// S3 methods on a connection of another kind say so with a code.
func TestClientsRefuseOtherKinds(t *testing.T) {
	reg := testRegistry(t)
	m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
	if err != nil {
		t.Fatalf("conn.Open(): %v", err)
	}
	c, err := m.Create(t.Context(), conn.Input{Name: "dir", Provider: testdir.ID,
		Settings: json.RawMessage(`{"root":"/tmp"}`)})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	cl := NewClients(m, reg)
	_, _, err = cl.For(t.Context(), c.ID)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Data.Kind != rpc.KindNotImplemented || re.Data.Detail != DetailKindNotS3 {
		t.Errorf("For() = %v, want kind %s, detail %s", err, rpc.KindNotImplemented, DetailKindNotS3)
	}
	if _, err := cl.ForBucket(t.Context(), c.ID, "b"); !errors.As(err, &re) ||
		re.Data.Detail != DetailKindNotS3 {
		t.Errorf("ForBucket() = %v, want detail %s", err, DetailKindNotS3)
	}
}
