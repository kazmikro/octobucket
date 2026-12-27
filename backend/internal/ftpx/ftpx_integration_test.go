//go:build integration

package ftpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/textproto"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jlaffaye/ftp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/itest/stand"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/source/sourcetest"
)

// The FTP test environment (deploy/ftp, make ftp-up).
type server struct {
	name     string
	settings ftpkind.Settings
	// plainAddr is where the server speaks plain FTP, for the commands the
	// kind itself has no call for (SITE CHMOD).
	plainAddr string
	// container runs the server, for what FTP has no command for (symbolic
	// links); its folder of the user is ftpHome.
	container string
}

const ftpHome = "/srv/ftp/"

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func caPEM(t testing.TB) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := getenv("OCTO_TEST_FTP_CA",
		filepath.Join(filepath.Dir(file), "..", "..", "..", "deploy", "ftp", "certs", "public.crt"))
	pem, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	return string(pem)
}

func hostPort(t testing.TB, env, def string) (string, int) {
	t.Helper()
	addr := getenv(env, def)
	i := strings.LastIndex(addr, ":")
	port, err := strconv.Atoi(addr[i+1:])
	if err != nil {
		t.Fatalf("%s=%q: %v", env, addr, err)
	}
	return addr[:i], port
}

// servers are every way to reach the test servers.
func servers(t testing.TB) []server {
	t.Helper()
	aHost, aPort := hostPort(t, "OCTO_TEST_FTP_A_ADDR", "127.0.0.1:19021")
	iHost, iPort := hostPort(t, "OCTO_TEST_FTP_A_TLS_ADDR", "127.0.0.1:19990")
	bHost, bPort := hostPort(t, "OCTO_TEST_FTP_B_ADDR", "127.0.0.1:19022")
	cHost, cPort := hostPort(t, "OCTO_TEST_FTP_A_LINKS_ADDR", "127.0.0.1:19023")
	stand.Require(t, stand.FTP, "run `make ftp-up`", func() error {
		return stand.Dial(net.JoinHostPort(aHost, strconv.Itoa(aPort)),
			net.JoinHostPort(iHost, strconv.Itoa(iPort)), net.JoinHostPort(bHost, strconv.Itoa(bPort)),
			net.JoinHostPort(cHost, strconv.Itoa(cPort)))
	})
	user := getenv("OCTO_TEST_FTP_USER", "octo")
	aPlain := net.JoinHostPort(aHost, strconv.Itoa(aPort))
	cPlain := net.JoinHostPort(cHost, strconv.Itoa(cPort))
	a := getenv("OCTO_TEST_FTP_A_CONTAINER", "octobucket-ftp-test-ftp-a-1")
	b := getenv("OCTO_TEST_FTP_B_CONTAINER", "octobucket-ftp-test-ftp-b-1")
	return []server{
		{"proftpd-plain", ftpkind.Settings{Host: aHost, Port: aPort, User: user, TLS: ftpkind.TLSNone}, aPlain, a},
		{"proftpd-explicit", ftpkind.Settings{Host: aHost, Port: aPort, User: user,
			TLS: ftpkind.TLSExplicit, CACert: caPEM(t)}, aPlain, a},
		{"proftpd-implicit", ftpkind.Settings{Host: iHost, Port: iPort, User: user,
			TLS: ftpkind.TLSImplicit, InsecureTLS: true}, aPlain, a},
		{"vsftpd-plain", ftpkind.Settings{Host: bHost, Port: bPort, User: user, TLS: ftpkind.TLSNone},
			net.JoinHostPort(bHost, strconv.Itoa(bPort)), b},
		{"proftpd-links-as-folders", ftpkind.Settings{Host: cHost, Port: cPort, User: user,
			TLS: ftpkind.TLSNone}, cPlain, getenv("OCTO_TEST_FTP_A_LINKS_CONTAINER", a)},
	}
}

// symlink makes a symbolic link in the folder the server serves to the
// connection of f, inside its container.
func (srv server) symlink(t *testing.T, f source.Files, link, target string) {
	t.Helper()
	fs, ok := f.(*files)
	if !ok {
		t.Fatalf("Files() = %T, want *files", f)
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("no docker to make a symbolic link on the server")
	}
	abs := ftpHome + getenv("OCTO_TEST_FTP_USER", "octo") + path.Join(fs.base, link)
	out, err := exec.Command(docker, "exec", srv.container, "sh", "-c", `ln -s "$1" "$2" && chown -h "$3" "$2"`,
		"sh", target, abs, getenv("OCTO_TEST_FTP_USER", "octo")).CombinedOutput()
	if err != nil {
		t.Skipf("cannot make a symbolic link in container %s: %v: %s", srv.container, err, out)
	}
}

func password() creds.Secret {
	return creds.NewSecret(getenv("OCTO_TEST_FTP_PASS", "octo-ftp-secret-0001"))
}

func newRuntime(t testing.TB) (*Runtime, source.Provider) {
	t.Helper()
	p := ftpkind.NewServer("ftpserver-test", source.Info{})
	reg, err := source.NewRegistry([]source.Kind{ftpkind.Kind{}}, p)
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime(reg)
	t.Cleanup(func() { _ = rt.Close() })
	return rt, p
}

func targetOf(t testing.TB, p source.Provider, s ftpkind.Settings, pass creds.Secret) source.Target {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return source.Target{Provider: p, Settings: raw,
		Secrets: map[string]creds.Secret{ftpkind.SecretPassword: pass}}
}

func randomName(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// scratch makes a new folder in the login folder of s, removed after the
// test; it returns the settings of a connection rooted in it.
func scratch(t *testing.T, rt *Runtime, p source.Provider, s ftpkind.Settings) ftpkind.Settings {
	t.Helper()
	ctx := context.Background()
	home, err := rt.Files(ctx, targetOf(t, p, s, password()))
	if err != nil {
		t.Fatalf("Files(%s) = %v", s.Addr(), err)
	}
	name := randomName("itest-")
	if err := home.Mkdir(ctx, name); err != nil {
		t.Fatalf("Mkdir(%s) = %v", name, err)
	}
	t.Cleanup(func() {
		if err := fsops.RemoveAll(context.Background(), home, name, nil); err != nil {
			t.Errorf("RemoveAll(%s) = %v", name, err)
		}
	})
	f, ok := home.(*files)
	if !ok {
		t.Fatalf("Files() = %T, want *files", home)
	}
	s.Root = strings.TrimSuffix(f.base, "/") + "/" + name
	return s
}

func siteChmod(t *testing.T, addr, mode, dir string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tp := textproto.NewConn(conn)
	if _, _, err := tp.ReadResponse(220); err != nil {
		t.Fatalf("greeting of %s: %v", addr, err)
	}
	for _, step := range []struct {
		cmd  string
		code int
	}{
		{"USER " + getenv("OCTO_TEST_FTP_USER", "octo"), 331},
		{"PASS " + password().Reveal(), 230},
		{"SITE CHMOD " + mode + " " + dir, 200},
	} {
		id, err := tp.Cmd("%s", step.cmd)
		if err != nil {
			t.Fatalf("%s: %v", strings.Fields(step.cmd)[0], err)
		}
		tp.StartResponse(id)
		_, msg, err := tp.ReadResponse(step.code)
		tp.EndResponse(id)
		if err != nil {
			t.Fatalf("%s on %s: %v (%s)", strings.Fields(step.cmd)[0], addr, err, msg)
		}
	}
}

func TestFilesContract(t *testing.T) {
	for _, srv := range servers(t) {
		t.Run(srv.name, func(t *testing.T) {
			rt, p := newRuntime(t)
			sourcetest.RunFiles(t, func(t *testing.T) source.Files {
				s := scratch(t, rt, p, srv.settings)
				f, err := rt.Files(context.Background(), targetOf(t, p, s, password()))
				if err != nil {
					t.Fatalf("Files() = %v", err)
				}
				return f
			}, sourcetest.WithoutFileReplacement(), sourcetest.WithSameRoot(func(t *testing.T, f source.Files) source.Files {
				fs, ok := f.(*files)
				if !ok {
					t.Fatalf("Files() = %T, want *files", f)
				}
				other := *fs
				return &other
			}), sourcetest.WithDenied(func(t *testing.T) source.Files {
				s := scratch(t, rt, p, srv.settings)
				siteChmod(t, srv.plainAddr, "555", s.Root)
				t.Cleanup(func() { siteChmod(t, srv.plainAddr, "755", s.Root) })
				f, err := rt.Files(context.Background(), targetOf(t, p, s, password()))
				if err != nil {
					t.Fatalf("Files() = %v", err)
				}
				return f
			}), sourcetest.WithLock(func(t *testing.T, f source.Files) {
				fs, ok := f.(*files)
				if !ok {
					t.Fatalf("Files() = %T, want *files", f)
				}
				siteChmod(t, srv.plainAddr, "555", fs.base)
				t.Cleanup(func() { siteChmod(t, srv.plainAddr, "755", fs.base) })
			}), sourcetest.WithSymlink(srv.symlink))
		})
	}
}

// The core reaches the files of the kind as source.Objects through fsops.
func TestObjectsContract(t *testing.T) {
	for _, srv := range servers(t) {
		t.Run(srv.name, func(t *testing.T) {
			rt, p := newRuntime(t)
			sourcetest.RunObjects(t, func(t *testing.T) source.Objects {
				target := targetOf(t, p, scratch(t, rt, p, srv.settings), password())
				return fsops.NewObjects(func(ctx context.Context) (source.Files, error) {
					return rt.Files(ctx, target)
				})
			}, sourcetest.WithoutFileReplacement(), sourcetest.WithSinglePage(), sourcetest.WithPathKeys())
		})
	}
}

func TestPrivateFileReplacement(t *testing.T) {
	for _, srv := range servers(t) {
		t.Run(srv.name, func(t *testing.T) {
			rt, p := newRuntime(t)
			s := scratch(t, rt, p, srv.settings)
			f, err := rt.Files(t.Context(), targetOf(t, p, s, password()))
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Write(t.Context(), "private", strings.NewReader("old")); err != nil {
				t.Fatal(err)
			}
			siteChmod(t, srv.plainAddr, "600", s.Root+"/private")
			if err := f.Write(t.Context(), "private", strings.NewReader("new")); !errors.Is(err, source.ErrPermission) {
				t.Fatalf("replace: %v", err)
			}
			reader, err := f.Open(t.Context(), "private", 0)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			data, err := io.ReadAll(reader)
			if err != nil || string(data) != "old" {
				t.Fatalf("private: %q %v", data, err)
			}
		})
	}
}

func TestFeatures(t *testing.T) {
	rt, p := newRuntime(t)
	all := servers(t)
	tests := []struct {
		srv  server
		want features
	}{
		{all[0], features{mlsd: true, mfmt: true, mdtm: true}},
		{all[3], features{mdtm: true}},
	}
	for _, tt := range tests {
		pl, err := rt.pool(targetOf(t, p, tt.srv.settings, password()))
		if err != nil {
			t.Fatal(err)
		}
		got, base, err := pl.probe(context.Background())
		if err != nil || got != tt.want || base == "" {
			t.Errorf("%s: probe() = %+v, %q, %v; want %+v and a base folder", tt.srv.name, got, base, err, tt.want)
		}
	}
}

func TestTest(t *testing.T) {
	rt, p := newRuntime(t)
	all := servers(t)
	explicitNoCA := all[1].settings
	explicitNoCA.CACert = ""
	missingRoot := all[0].settings
	missingRoot.Root = "/no-such-folder"
	unreachable := all[0].settings
	unreachable.Port = 1
	tests := []struct {
		name         string
		give         ftpkind.Settings
		givePass     creds.Secret
		wantKind     string
		wantDetail   string
		wantWarnings []string
	}{
		{name: "plain", give: all[0].settings, givePass: password()},
		{name: "explicit with CA", give: all[1].settings, givePass: password()},
		{name: "implicit insecure", give: all[2].settings, givePass: password(),
			wantWarnings: []string{"insecureTls"}},
		{name: "vsftpd", give: all[3].settings, givePass: password()},
		{name: "wrong password", give: all[0].settings, givePass: creds.NewSecret("wrong"),
			wantKind: rpc.KindAuth},
		{name: "unknown CA", give: explicitNoCA, givePass: password(), wantKind: rpc.KindTLS},
		{name: "missing root", give: missingRoot, givePass: password(),
			wantKind: rpc.KindNotFound, wantDetail: source.ProblemRootNotFound},
		{name: "unreachable", give: unreachable, givePass: password(), wantKind: rpc.KindNetwork},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := rt.Test(context.Background(), targetOf(t, p, tt.give, tt.givePass))
			if tt.wantKind == "" {
				if err != nil {
					t.Fatalf("Test() = %v", err)
				}
				if !slices.Equal(res.Warnings, append([]string{}, tt.wantWarnings...)) {
					t.Errorf("Warnings = %q, want %q", res.Warnings, tt.wantWarnings)
				}
				if res.BucketCount != nil || len(res.Features) == 0 {
					t.Errorf("TestResult = %+v, want no bucket count and the matrix", res)
				}
				return
			}
			var re *rpc.Error
			if !errors.As(err, &re) || re.Data == nil || re.Data.Kind != tt.wantKind ||
				re.Data.Detail != tt.wantDetail {
				t.Errorf("Test() = %v, want kind %s detail %q", err, tt.wantKind, tt.wantDetail)
			}
			if err != nil && strings.Contains(err.Error(), password().Reveal()) {
				t.Errorf("Test() error carries the password: %v", err)
			}
		})
	}
}

// The remote works in rclone: what Files wrote, rclone lists, and what rclone
// writes, Files reads, with the times rclone sets.
func TestRemoteWithRclone(t *testing.T) {
	bin, err := rclone.Find(context.Background(), "")
	if err != nil {
		t.Skipf("rclone not found: %v", err)
	}
	for _, srv := range servers(t) {
		t.Run(srv.name, func(t *testing.T) {
			ctx := context.Background()
			rt, p := newRuntime(t)
			s := scratch(t, rt, p, srv.settings)
			tgt := targetOf(t, p, s, password())
			f, err := rt.Files(ctx, tgt)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Mkdir(ctx, "sub"); err != nil {
				t.Fatal(err)
			}
			if err := f.Write(ctx, "sub/.hidden", strings.NewReader("h")); err != nil {
				t.Fatal(err)
			}
			rm, err := rt.Remote(ctx, tgt, source.Location{Prefix: "sub"})
			if err != nil {
				t.Fatalf("Remote() = %v", err)
			}
			args := []string{"--config", ""}
			for _, ca := range rm.CACerts {
				path := filepath.Join(t.TempDir(), "ca.pem")
				if err := os.WriteFile(path, []byte(ca), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--ca-cert", path)
			}
			env := os.Environ()
			for k, v := range rm.Config {
				env = append(env, "RCLONE_CONFIG_X_"+k+"="+v)
			}
			run := func(a ...string) string {
				t.Helper()
				cmd := exec.Command(bin.Path, append(append([]string{}, a...), args...)...)
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("rclone %s: %v\n%s", strings.Join(a, " "), err, out)
				}
				if strings.Contains(string(out), password().Reveal()) {
					t.Errorf("rclone output carries the password")
				}
				return string(out)
			}
			if got := run("lsf", "X:"+rm.Path); !strings.Contains(got, ".hidden") {
				t.Errorf("rclone lsf = %q, want .hidden (hidden files listed)", got)
			}
			local := filepath.Join(t.TempDir(), "up.txt")
			if err := os.WriteFile(local, []byte("from rclone"), 0o600); err != nil {
				t.Fatal(err)
			}
			run("copyto", local, "X:"+rm.Path+"/up.txt")
			e, err := f.Stat(ctx, "sub/up.txt")
			if err != nil || e.Size != int64(len("from rclone")) {
				t.Fatalf("Stat(sub/up.txt) = %+v, %v", e, err)
			}
			fi, _ := os.Stat(local)
			if d := e.ModTime.Sub(fi.ModTime()); d < -2e9 || d > 2e9 {
				t.Errorf("ModTime = %v, want the local %v (rclone sets it)", e.ModTime, fi.ModTime())
			}
		})
	}
}

// A pool opens at most maxConns sessions: a call beyond waits for one to come
// back or for its context; a download canceled halfway leaves the pool usable.
func TestPoolLimitsAndCancel(t *testing.T) {
	ctx := context.Background()
	rt, p := newRuntime(t)
	srv := servers(t)[0]
	s := scratch(t, rt, p, srv.settings)
	f, err := rt.Files(ctx, targetOf(t, p, s, password()))
	if err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", 8<<20)
	if err := f.Write(ctx, "big", strings.NewReader(big)); err != nil {
		t.Fatal(err)
	}
	var readers []io.ReadCloser
	for range maxConns {
		r, err := f.Open(ctx, "big", 0)
		if err != nil {
			t.Fatalf("Open() = %v", err)
		}
		readers = append(readers, r)
	}
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if _, err := f.Stat(short, "big"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stat() with every session busy = %v, want the deadline", err)
	}
	for _, r := range readers {
		if err := r.Close(); err != nil {
			t.Errorf("Close(reader before its end) = %v", err)
		}
	}
	if _, err := f.Stat(ctx, "big"); err != nil {
		t.Errorf("Stat() after the readers closed = %v", err)
	}

	cctx, ccancel := context.WithCancel(ctx)
	r, err := f.Open(cctx, "big", 0)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1<<16)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatal(err)
	}
	ccancel()
	if _, err := io.Copy(io.Discard, r); err == nil {
		t.Error("reading after cancel = nil error, want the transfer aborted")
	}
	_ = r.Close()
	if got, err := f.Stat(ctx, "big"); err != nil || got.Size != int64(len(big)) {
		t.Errorf("Stat() after a canceled download = %+v, %v", got, err)
	}
}

// Forget retires the pools of a connection: their idle sessions end, a
// session in use ends when it comes back, the files opened before keep
// working on sessions of their own, and the next Files makes a new pool.
// The pools of other connections stay.
func TestForgetRetiresThePools(t *testing.T) {
	ctx := context.Background()
	rt, p := newRuntime(t)
	srv := servers(t)[0]
	s := scratch(t, rt, p, srv.settings)
	target, other := targetOf(t, p, s, password()), targetOf(t, p, s, password())
	target.ConnID, other.ConnID = "c1", "c2"
	f, err := rt.Files(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Write(ctx, "a", strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Files(ctx, other); err != nil {
		t.Fatal(err)
	}
	old, err := rt.pool(target)
	if err != nil {
		t.Fatal(err)
	}
	busy, err := old.get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Stat(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	old.mu.Lock()
	idle := len(old.idle)
	old.mu.Unlock()
	if idle != 1 || len(old.slots) != 2 {
		t.Fatalf("before Forget: %d idle sessions, %d open, want 1 idle of 2", idle, len(old.slots))
	}

	rt.Forget("c1")
	rt.mu.Lock()
	keys := slices.Sorted(maps.Keys(rt.pools))
	rt.mu.Unlock()
	if slices.ContainsFunc(keys, func(k string) bool { return strings.HasPrefix(k, "c1/") }) ||
		!slices.ContainsFunc(keys, func(k string) bool { return strings.HasPrefix(k, "c2/") }) {
		t.Errorf("pools after Forget(c1) = %q, want the one of c2 and none of c1", keys)
	}
	if err := busy.run(ctx, (*ftp.ServerConn).NoOp); err != nil {
		t.Errorf("NoOp on the session in use during Forget = %v", err)
	}
	old.put(busy, true)
	if got, err := f.Stat(ctx, "a"); err != nil || got.Size != 3 {
		t.Errorf("Stat() on files opened before Forget = %+v, %v, want the file of 3 bytes", got, err)
	}
	old.mu.Lock()
	idle = len(old.idle)
	old.mu.Unlock()
	if idle != 0 || len(old.slots) != 0 {
		t.Errorf("retired pool: %d idle sessions, %d open, want none", idle, len(old.slots))
	}
	again, err := rt.pool(target)
	if err != nil {
		t.Fatal(err)
	}
	if again == old {
		t.Error("pool() after Forget returned the retired pool, want a new one")
	}
}
