package jobs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/s3kind"
)

// A jobs.json of the time connection sides were called "s3" loads: the
// sides become "connection", the job runs (its remote is the connection's)
// and the file is saved in the current form.
func TestLegacyJobsLoadRunAndAreSavedAnew(t *testing.T) {
	dir := t.TempDir()
	providers := builtin.Registry()
	if err := providers.SetRuntime(s3kind.KindID, fakeRuntime{}); err != nil {
		t.Fatal(err)
	}
	cm, err := conn.Open(dir, creds.NewMemory(), providers)
	if err != nil {
		t.Fatal(err)
	}
	c := addConn(t, cm, "alice", "http://127.0.0.1:9")
	src := t.TempDir()
	old := `{"jobs":[{"id":"j1","name":"old","mode":"copy",
		"source":{"type":"local","path":` + quote(src) + `},
		"dest":{"type":"s3","connectionId":"` + c + `","bucket":"b","prefix":"p/"},
		"options":{"transfers":4,"retries":3},"run":{"state":"done","stats":{},"errors":[]}}]}`
	if err := os.WriteFile(filepath.Join(dir, "jobs.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	vault, err := keys.Open(dir, creds.NewMemory())
	if err != nil {
		t.Fatal(err)
	}
	m, err := Open(dir, cm, fakeReader{objects: map[string]byte{}}, providers, vault, nil)
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	j, err := m.Get("j1")
	if err != nil {
		t.Fatal(err)
	}
	want := Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b", Prefix: "p/"}
	if j.Dest != want {
		t.Errorf("Dest = %+v, want %+v", j.Dest, want)
	}
	p, err := m.prepare(t.Context(), j)
	if err != nil {
		t.Fatalf("prepare() = %v", err)
	}
	defer p.clean()
	if p.spec.Dst != "DST:root/b/p/" {
		t.Errorf("Dst = %q, want the remote of the connection", p.spec.Dst)
	}
	data, err := os.ReadFile(filepath.Join(dir, "jobs.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"s3"`) || !strings.Contains(string(data), `"connection"`) {
		t.Errorf("jobs.json still has the old side type:\n%s", data)
	}
}

// Clients send "connection": the old name is refused like any other type.
func TestLegacySideTypeIsRefusedOnTheWire(t *testing.T) {
	m, cm := newManager(t)
	c := addConn(t, cm, "alice", "http://127.0.0.1:9")
	in := Input{Name: "n", Mode: rclone.ModeCopy,
		Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:   Endpoint{Type: legacyConnectionType, ConnID: c, Bucket: "b"}}
	valid := in
	valid.Dest.Type = EndpointConnection
	j, err := m.Create(t.Context(), valid)
	if err != nil {
		t.Fatalf("Create(dest type connection) = %v", err)
	}
	for name, err := range map[string]error{
		"Validate": validateNew(t.Context(), m, in),
		"Create":   jobErr(m.Create(t.Context(), in)),
		"Update":   jobErr(m.Update(t.Context(), j.ID, in)),
	} {
		if got := problem(err); got != "dest/"+ProblemEndpointType {
			t.Errorf("%s(dest type s3) = %v, want problem %s on dest", name, err, ProblemEndpointType)
		}
	}
}

func jobErr(_ Job, err error) error { return err }

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
