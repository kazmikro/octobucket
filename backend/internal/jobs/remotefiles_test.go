package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// filesRuntime describes remotes with options that are files: a secret one
// and one that is not. Bucket "refused" fails, bucket "twice" also sets the
// key as a plain option.
type filesRuntime struct{}

func (filesRuntime) Test(context.Context, source.Target) (source.TestResult, error) {
	return source.TestResult{}, nil
}

func (filesRuntime) Remote(_ context.Context, t source.Target, loc source.Location) (source.Remote, error) {
	if loc.Bucket == "refused" {
		return source.Remote{}, rpc.Errorf(rpc.KindAccessDenied, "refused")
	}
	r := source.Remote{
		Config: map[string]string{"TYPE": "fake"},
		Path:   loc.Bucket,
		Files: []source.RemoteFile{
			{Option: "KEY_FILE", Content: "KEY of " + t.Name, Secret: true},
			{Option: "KNOWN_HOSTS_FILE", Content: "hosts of " + t.Name},
		},
	}
	if loc.Bucket == "twice" {
		r.Config["KEY_FILE"] = "/elsewhere"
	}
	return r, nil
}

// newRemoteFilesManager has the S3 kind describe its remotes with filesRuntime
// and makes the temporary folder of the test the one runs write into.
func newRemoteFilesManager(t *testing.T) (*Manager, func(name string) string, string) {
	t.Helper()
	providers := builtin.Registry()
	if err := providers.SetRuntime(s3kind.KindID, filesRuntime{}); err != nil {
		t.Fatalf("SetRuntime(s3): %v", err)
	}
	m, cm := newManagerWith(t, providers)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	add := func(name string) string { return addConn(t, cm, name, "http://127.0.0.1:19000/"+name) }
	return m, add, tmp
}

// runFolders are the folders of runs left in tmp.
func runFolders(t *testing.T, tmp string) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(tmp, "octobucket-run-*"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

// filesOf reads the files the env of a spec points to, by option.
func filesOf(t *testing.T, s rclone.Spec) map[string]string {
	t.Helper()
	out := make(map[string]string)
	for _, kv := range s.Env {
		k, path, _ := strings.Cut(kv, "=")
		if !strings.HasSuffix(k, "_FILE") {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("file of %s: %v", k, err)
			continue
		}
		out[k] = string(data)
		if runtime.GOOS == "windows" {
			continue
		}
		for _, p := range []struct {
			path string
			want fs.FileMode
		}{{path, 0o600}, {filepath.Dir(path), 0o700 | fs.ModeDir}} {
			fi, err := os.Stat(p.path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode() != p.want {
				t.Errorf("mode of %s = %v, want %v", p.path, fi.Mode(), p.want)
			}
		}
	}
	return out
}

func TestPrepareWritesRemoteFiles(t *testing.T) {
	m, add, tmp := newRemoteFilesManager(t)
	a, b := add("a"), add("b")
	p, err := m.prepare(t.Context(), Job{ID: "j", Name: "j", Mode: rclone.ModeCopy,
		Source: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "src"},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: b, Bucket: "dst"}})
	if err != nil {
		t.Fatalf("prepare(): %v", err)
	}
	want := map[string]string{
		"RCLONE_CONFIG_SRC_KEY_FILE": "KEY of a", "RCLONE_CONFIG_SRC_KNOWN_HOSTS_FILE": "hosts of a",
		"RCLONE_CONFIG_DST_KEY_FILE": "KEY of b", "RCLONE_CONFIG_DST_KNOWN_HOSTS_FILE": "hosts of b",
	}
	if diff := cmp.Diff(want, filesOf(t, p.spec)); diff != "" {
		t.Errorf("files of prepare().spec.Env mismatch (-want +got):\n%s", diff)
	}
	const raw = "cannot parse KEY of a, hosts of a"
	if got := p.scrubText(raw); strings.Contains(got, "KEY of a") || !strings.Contains(got, "hosts of a") {
		t.Errorf("scrubText(%q) = %q, want the secret file removed and the other kept", raw, got)
	}
	if left := runFolders(t, tmp); len(left) != 1 {
		t.Errorf("folders of runs = %v, want one for the run", left)
	}
	p.clean()
	if left := runFolders(t, tmp); len(left) != 0 {
		t.Errorf("folders of runs after clean() = %v, want none", left)
	}
}

// A prepare that fails after a side wrote its files removes them: nobody
// calls clean then.
func TestPrepareRemovesFilesWhenItFails(t *testing.T) {
	tests := []struct {
		name     string
		giveDst  string
		wantKind string
	}{
		{"the other side refused", "refused", rpc.KindAccessDenied},
		{"an option set twice", "twice", rpc.KindInternal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, add, tmp := newRemoteFilesManager(t)
			a, b := add("a"), add("b")
			_, err := m.prepare(t.Context(), Job{ID: "j", Name: "j", Mode: rclone.ModeCopy,
				Source: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "src"},
				Dest:   Endpoint{Type: EndpointConnection, ConnID: b, Bucket: tt.giveDst}})
			if got := rpc.AsError(err).Kind(); err == nil || got != tt.wantKind {
				t.Fatalf("prepare() = %v (kind %s), want kind %s", err, got, tt.wantKind)
			}
			if left := runFolders(t, tmp); len(left) != 0 {
				t.Errorf("folders of runs after a failed prepare = %v, want none", left)
			}
		})
	}
}

// filesRunner reads the files of a run while it runs, then ends it as end
// says.
type filesRunner struct {
	seen *map[string]string
	end  func(ctx context.Context) (rclone.Result, error)
	t    *testing.T
}

func (r filesRunner) DryRun(_ context.Context, s rclone.Spec) (rclone.Plan, error) {
	*r.seen = filesOf(r.t, s)
	return rclone.Plan{}, nil
}

func (r filesRunner) Run(
	ctx context.Context, s rclone.Spec, _ func(rclone.Stats), _ func(int),
) (rclone.Result, error) {
	*r.seen = filesOf(r.t, s)
	return r.end(ctx)
}

// The files are there while rclone runs and gone after the run, however
// it ends; what rclone reports of a secret file is scrubbed.
func TestRunRemovesRemoteFiles(t *testing.T) {
	blocked := func(ctx context.Context) (rclone.Result, error) {
		<-ctx.Done()
		return rclone.Result{}, ctx.Err()
	}
	tests := []struct {
		name      string
		giveEnd   func(ctx context.Context) (rclone.Result, error)
		giveStop  func(m *Manager, id string) error
		wantState State
	}{
		{name: "done", giveEnd: func(context.Context) (rclone.Result, error) {
			return rclone.Result{}, nil
		}, wantState: StateDone},
		{name: "failed", giveEnd: func(context.Context) (rclone.Result, error) {
			return rclone.Result{}, rpc.Errorf(rpc.KindInternal, "rclone: bad key KEY of c")
		}, wantState: StateFailed},
		{name: "canceled", giveEnd: blocked, giveStop: func(m *Manager, id string) error {
			return m.Cancel(id)
		}, wantState: StateCanceled},
		{name: "backend shutting down", giveEnd: blocked, giveStop: func(m *Manager, _ string) error {
			m.Shutdown()
			return nil
		}, wantState: StateCanceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, add, tmp := newRemoteFilesManager(t)
			c := add("c")
			synctest.Test(t, func(t *testing.T) {
				var seen map[string]string
				m.findRunner = func(context.Context) (runner, error) {
					return filesRunner{seen: &seen, end: tt.giveEnd, t: t}, nil
				}
				j, err := m.Create(t.Context(), Input{Name: "j", Mode: rclone.ModeCopy,
					Source: Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
					Dest:   Endpoint{Type: EndpointLocal, Path: t.TempDir()}})
				if err != nil {
					t.Fatalf("Create(): %v", err)
				}
				if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
					t.Fatalf("Run(): %v", err)
				}
				synctest.Wait()
				if tt.giveStop != nil {
					if err := tt.giveStop(m, j.ID); err != nil {
						t.Fatalf("stop: %v", err)
					}
					synctest.Wait()
				}
				want := map[string]string{
					"RCLONE_CONFIG_SRC_KEY_FILE": "KEY of c", "RCLONE_CONFIG_SRC_KNOWN_HOSTS_FILE": "hosts of c",
				}
				if diff := cmp.Diff(want, seen); diff != "" {
					t.Errorf("files during the run mismatch (-want +got):\n%s", diff)
				}
				got, err := m.Get(j.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got.Run.State != tt.wantState || strings.Contains(got.Run.Message, "KEY of c") {
					t.Errorf("run = %+v, want state %s and no secret in the message", got.Run, tt.wantState)
				}
				if left := runFolders(t, tmp); len(left) != 0 {
					t.Errorf("folders of runs after the run = %v, want none", left)
				}
				m.Shutdown()
			})
		})
	}
}

func TestDryRunRemovesRemoteFiles(t *testing.T) {
	m, add, tmp := newRemoteFilesManager(t)
	c := add("c")
	var seen map[string]string
	m.findRunner = func(context.Context) (runner, error) {
		return filesRunner{seen: &seen, t: t}, nil
	}
	j, err := m.Create(t.Context(), Input{Name: "j", Mode: rclone.ModeSync,
		Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"}})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	if _, err := m.DryRun(t.Context(), j.ID); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("DryRun(): %v", err)
	}
	if seen["RCLONE_CONFIG_DST_KEY_FILE"] != "KEY of c" {
		t.Errorf("files during the dry run = %v, want the key of c", seen)
	}
	if left := runFolders(t, tmp); len(left) != 0 {
		t.Errorf("folders of runs after the dry run = %v, want none", left)
	}
	m.Shutdown()
}

// End to end with a kind: testtrust hands rclone its pin as a file of the
// run, which is there while rclone runs and gone after.
func TestRunHandsThePinToRclone(t *testing.T) {
	providers := builtin.DebugRegistry()
	rt := testdir.NewRuntime(providers)
	if err := providers.SetRuntime(testdir.KindID, rt); err != nil {
		t.Fatalf("SetRuntime(testdir): %v", err)
	}
	m, cm := newManagerWith(t, providers)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	root := t.TempDir()
	p, _ := providers.Provider(testdir.TrustID)
	raw, _ := json.Marshal(testdir.Settings{Root: root})
	_, err := rt.Test(t.Context(), source.Target{Provider: p, Settings: raw})
	pin, ok := rpc.AsError(err).Data.Params["pin"].(source.Pin)
	if !ok {
		t.Fatalf("Test(no pin) = %v, want an untrusted error with the pin", err)
	}
	raw, _ = json.Marshal(testdir.Settings{Root: root, HostKey: &pin})
	c, err := cm.Create(t.Context(), conn.Input{Name: "trusted", Provider: testdir.TrustID, Settings: raw})
	if err != nil {
		t.Fatalf("conn.Create(testtrust): %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		var seen map[string]string
		m.findRunner = func(context.Context) (runner, error) {
			return filesRunner{seen: &seen, t: t, end: func(context.Context) (rclone.Result, error) {
				return rclone.Result{}, nil
			}}, nil
		}
		j, err := m.Create(t.Context(), Input{Name: "j", Mode: rclone.ModeCopy,
			Source: Endpoint{Type: EndpointConnection, ConnID: c.ID},
			Dest:   Endpoint{Type: EndpointLocal, Path: t.TempDir()}})
		if err != nil {
			t.Fatalf("Create(): %v", err)
		}
		if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
			t.Fatalf("Run(): %v", err)
		}
		synctest.Wait()
		want := map[string]string{"RCLONE_CONFIG_SRC_KNOWN_HOSTS_FILE": pin.Value + "\n"}
		if diff := cmp.Diff(want, seen); diff != "" {
			t.Errorf("files during the run mismatch (-want +got):\n%s", diff)
		}
		if left := runFolders(t, tmp); len(left) != 0 {
			t.Errorf("folders of runs after the run = %v, want none", left)
		}
		m.Shutdown()
	})
}
