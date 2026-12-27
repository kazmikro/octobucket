package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// newFilesManager has the debug providers, among them a kind without
// buckets (ftp).
func newFilesManager(t *testing.T) (*Manager, *conn.Manager) {
	t.Helper()
	return newManagerWith(t, builtin.DebugRegistry())
}

func addFTPConn(t *testing.T, cm *conn.Manager, user, root string) string {
	t.Helper()
	settings, _ := json.Marshal(map[string]any{"host": "ftp.example.com", "user": user,
		"tls": "explicit", "root": root})
	c, err := cm.Create(t.Context(), conn.Input{
		Name: "ftp " + user, Provider: "ftpserver", Settings: settings,
		Secrets: map[string]*string{ftpkind.SecretPassword: secret("pw-" + user)},
	})
	if err != nil {
		t.Fatalf("conn.Manager.Create(ftp %s): %v", user, err)
	}
	return c.ID
}

func TestValidateSidesWithoutBuckets(t *testing.T) {
	m, cm := newFilesManager(t)
	a := addFTPConn(t, cm, "alice", "/pub")
	b := addFTPConn(t, cm, "bob", "/pub")
	other := addFTPConn(t, cm, "carol", "/other")
	local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
	ftp := func(conn, prefix string) Endpoint {
		return Endpoint{Type: EndpointConnection, ConnID: conn, Prefix: prefix}
	}
	tests := []struct {
		name string
		give Input
		want string
	}{
		{"to ftp", Input{Name: "n", Mode: rclone.ModeSync, Source: local, Dest: ftp(a, "")}, ""},
		{"ftp to ftp", Input{Name: "n", Mode: rclone.ModeSync, Source: ftp(a, "x"),
			Dest: ftp(other, "x")}, ""},
		{"sibling folders", Input{Name: "n", Mode: rclone.ModeSync, Source: ftp(a, "x"),
			Dest: ftp(a, "xy")}, ""},
		{"nested on one connection", Input{Name: "n", Mode: rclone.ModeSync, Source: ftp(a, "x"),
			Dest: ftp(a, "x/y")}, "dest/" + ProblemOverlap},
		{"nested through two users", Input{Name: "n", Mode: rclone.ModeSync, Source: ftp(a, ""),
			Dest: ftp(b, "backup")}, "dest/" + ProblemOverlap},
		{"sibling folders on a boundary", Input{Name: "n", Mode: rclone.ModeSync,
			Source: ftp(a, "a/b"), Dest: ftp(a, "a/bc")}, ""},
		{"same", Input{Name: "n", Mode: rclone.ModeSync, Source: ftp(a, "x/"),
			Dest: ftp(a, "/x")}, "dest/" + ProblemSame},
		{"outside", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: ftp(a, "../etc")}, "dest/" + ProblemPathOutside},
		{"key", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: Endpoint{Type: EndpointConnection, ConnID: a, KeyID: "k"}}, "dest/" + ProblemKeyNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := problem(validateNew(t.Context(), m, tt.give)); got != tt.want {
				t.Errorf("Validate() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Connections with different roots on one server reach one storage: their
// sides overlap by the whole path, root and prefix.
func TestValidateNestedRoots(t *testing.T) {
	m, cm := newFilesManager(t)
	data := addFTPConn(t, cm, "alice", "/data")
	archive := addFTPConn(t, cm, "bob", "/data/archive")
	sibling := addFTPConn(t, cm, "carol", "/data/other")
	longer := addFTPConn(t, cm, "dave", "/database")
	home := addFTPConn(t, cm, "erin", "")
	ftp := func(conn, prefix string) Endpoint {
		return Endpoint{Type: EndpointConnection, ConnID: conn, Prefix: prefix}
	}
	tests := []struct {
		name    string
		giveSrc Endpoint
		giveDst Endpoint
		want    string
	}{
		{"child root into parent", ftp(archive, ""), ftp(data, ""), "dest/" + ProblemOverlap},
		{"parent into child root", ftp(data, ""), ftp(archive, "x"), "dest/" + ProblemOverlap},
		{"prefix reaches the other root", ftp(data, "archive/2026"), ftp(archive, ""),
			"dest/" + ProblemOverlap},
		{"same folder", ftp(data, "archive"), ftp(archive, ""), "dest/" + ProblemOverlap},
		{"sibling roots", ftp(archive, ""), ftp(sibling, ""), ""},
		{"sibling of the other root", ftp(data, "archive2"), ftp(archive, ""), ""},
		{"root a prefix of the other by name only", ftp(data, ""), ftp(longer, ""), ""},
		{"login folder is unknown", ftp(home, ""), ftp(data, ""), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := problem(validateNew(t.Context(), m, Input{Name: "n", Mode: rclone.ModeSync,
				Source: tt.giveSrc, Dest: tt.giveDst})); got != tt.want {
				t.Errorf("Validate() = %q, want %q", got, tt.want)
			}
			j := Job{ID: "old", Name: "old", Mode: rclone.ModeSync,
				Source: tt.giveSrc, Dest: tt.giveDst}
			j.Source.Prefix, j.Dest.Prefix = folderOf(j.Source.Prefix), folderOf(j.Dest.Prefix)
			if got := problem(m.checkOverlap(j.Source, j.Dest)); got != tt.want {
				t.Errorf("checkOverlap() of a saved job = %q, want %q", got, tt.want)
			}
		})
	}
}

func folderOf(prefix string) string {
	if prefix == "" {
		return ""
	}
	return prefix + "/"
}

func TestCreateNormalizesSidesWithoutBuckets(t *testing.T) {
	m, cm := newFilesManager(t)
	a := addFTPConn(t, cm, "alice", "")
	j, err := m.Create(t.Context(), Input{Name: "n", Mode: rclone.ModeCopy,
		Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "ignored", Prefix: "/a//b"}})
	if err != nil {
		t.Fatalf("Create() = %v", err)
	}
	want := Endpoint{Type: EndpointConnection, ConnID: a, Prefix: "a/b/"}
	if j.Dest != want {
		t.Errorf("Dest = %+v, want %+v", j.Dest, want)
	}
	if got := j.Dest.String(); got != "/a/b/" {
		t.Errorf("Dest.String() = %q, want /a/b/", got)
	}
}

// The remote of a side without a bucket is the path in the connection.
func TestPrepareSideWithoutBucket(t *testing.T) {
	providers := builtin.DebugRegistry()
	if err := providers.SetRuntime(ftpkind.KindID, pathRuntime{}); err != nil {
		t.Fatal(err)
	}
	m, cm := newManagerWith(t, providers)
	a := addFTPConn(t, cm, "alice", "")
	j, err := m.Create(t.Context(), Input{Name: "n", Mode: rclone.ModeSync,
		Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Prefix: "backup"}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.prepare(t.Context(), j)
	if err != nil {
		t.Fatalf("prepare() = %v", err)
	}
	defer p.clean()
	if p.spec.Dst != "DST:backup/" {
		t.Errorf("Dst = %q, want the remote at the path", p.spec.Dst)
	}
	if !slices.Contains(p.spec.Env, "RCLONE_CONFIG_DST_TYPE=path") {
		t.Errorf("Env = %q, want RCLONE_CONFIG_DST_TYPE=path", p.spec.Env)
	}
}

// pathRuntime is a runtime of a kind without buckets that needs no server.
type pathRuntime struct{}

func (pathRuntime) Test(context.Context, source.Target) (source.TestResult, error) {
	return source.TestResult{}, nil
}

func (pathRuntime) Remote(_ context.Context, _ source.Target, loc source.Location) (source.Remote, error) {
	if loc.Bucket != "" {
		return source.Remote{}, errors.New("a bucket for a kind without buckets")
	}
	return source.Remote{Config: map[string]string{"TYPE": "path"}, Path: loc.Prefix}, nil
}

// A side taken from a listing or from a saved job is the folder it names:
// "\" is a character of its name. Only a path a person typed has it as a
// separator.
func TestSideKeepsBackslashUnlessTyped(t *testing.T) {
	providers := builtin.DebugRegistry()
	if err := providers.SetRuntime(ftpkind.KindID, pathRuntime{}); err != nil {
		t.Fatal(err)
	}
	m, cm := newManagerWith(t, providers)
	a := addFTPConn(t, cm, "alice", "")
	tests := []struct {
		name       string
		give       Endpoint
		wantPrefix string
		wantRemote string
	}{
		{
			name:       "listed",
			give:       Endpoint{Type: EndpointConnection, ConnID: a, Prefix: `reports\2026/`},
			wantPrefix: `reports\2026/`,
			wantRemote: `DST:reports\2026/`,
		},
		{
			name: "typed",
			give: Endpoint{
				Type: EndpointConnection, ConnID: a, Prefix: `\reports\2026`, PrefixTyped: true,
			},
			wantPrefix: "reports/2026/",
			wantRemote: "DST:reports/2026/",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := Input{
				Name: "n", Mode: rclone.ModeSync,
				Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()}, Dest: tt.give,
			}
			want := Endpoint{Type: EndpointConnection, ConnID: a, Prefix: tt.wantPrefix}
			j, err := m.Create(t.Context(), in)
			if err != nil {
				t.Fatalf("Create() = %v", err)
			}
			if j.Dest != want {
				t.Errorf("Create() Dest = %+v, want %+v", j.Dest, want)
			}
			p, err := m.prepare(t.Context(), j)
			if err != nil {
				t.Fatalf("prepare() = %v", err)
			}
			defer p.clean()
			if p.spec.Dst != tt.wantRemote {
				t.Errorf("Dst = %q, want %q", p.spec.Dst, tt.wantRemote)
			}
			in.Dest = j.Dest
			again, err := m.Update(t.Context(), j.ID, in)
			if err != nil {
				t.Fatalf("Update() of the saved job = %v", err)
			}
			if again.Dest != want {
				t.Errorf("Update() Dest = %+v, want %+v", again.Dest, want)
			}
		})
	}
}

// The CA file of a job trusts the system's certificates too: rclone trusts
// only that file for both sides once it is given.
func TestWriteCAFileKeepsSystemCertificates(t *testing.T) {
	name, err := writeCAFile([]string{"CUSTOM-1", "CUSTOM-2"}, []byte("SYSTEM\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "SYSTEM\nCUSTOM-1\nCUSTOM-2\n"; got != want {
		t.Errorf("CA file = %q, want %q", got, want)
	}
	if len(systemCABundle()) == 0 {
		t.Error("systemCABundle() = nothing on this system, want its trusted certificates")
	}
}

type canonicalRuntime struct {
	pathRuntime
	dirs map[string]string
}

func (rt canonicalRuntime) Remote(_ context.Context, _ source.Target, loc source.Location) (source.Remote, error) {
	return source.Remote{Config: map[string]string{"TYPE": "path"}, Path: rt.dirs[loc.Prefix], CanonicalPath: true}, nil
}

func TestSyncUsesCanonicalDirectoryForOverlapAndBindsItToPreview(t *testing.T) {
	reg := builtin.DebugRegistry()
	rt := canonicalRuntime{dirs: map[string]string{"alias/": "/live/child", "archive/": "/live"}}
	if err := reg.SetRuntime(ftpkind.KindID, rt); err != nil {
		t.Fatal(err)
	}
	m, cm := newManagerWith(t, reg)
	id := addFTPConn(t, cm, "alice", "/data")
	j, err := m.Create(t.Context(), Input{Name: "paths", Mode: rclone.ModeSync, Source: Endpoint{Type: EndpointConnection, ConnID: id, Prefix: "alias/"}, Dest: Endpoint{Type: EndpointConnection, ConnID: id, Prefix: "archive/"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.prepare(t.Context(), j); problem(err) != "dest/"+ProblemOverlap {
		t.Fatalf("resolved overlap: %v", err)
	}
	var ran rclone.Spec
	m.findRunner = func(context.Context) (runner, error) { return planRunner{plan: rclone.Plan{}, ran: &ran}, nil }
	rt.dirs["archive/"] = "/independent"
	if _, err := m.DryRun(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	stored, err := m.find(j.ID)
	if err != nil {
		m.mu.Unlock()
		t.Fatal(err)
	}
	snapshot := clone(stored)
	m.mu.Unlock()
	rt.dirs["archive/"] = "/other"
	_, _, err = m.execute(t.Context(), planRunner{ran: &ran}, j.ID, snapshot, 0)
	if err == nil || rpc.AsError(err).Data.Detail != DetailDryRunStale || ran.Dst != "" {
		t.Fatalf("retargeted dry-run: %v, ran %+v", err, ran)
	}
}
