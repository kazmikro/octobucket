//go:build integration || realprovider

package itest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/ftpx"
	"octobucket/backend/internal/itest/stand"
	"octobucket/backend/internal/source"
)

// FTPServer is a server of the FTP test environment (deploy/ftp).
type FTPServer struct {
	Addr string // host:port of plain FTP (and explicit TLS where TLSAddr is set)
	// TLSAddr is host:port of implicit TLS, "" where the server has none.
	TLSAddr string
}

// FTPEnv is the FTP test environment: ProFTPD (A) and vsftpd (B), both with
// the same user.
type FTPEnv struct {
	A, B       FTPServer
	User, Pass string
	// CACert is the path to the certificate of A's TLS.
	CACert string
	// Home is the folder the user logs into as the servers name it, the
	// same on both: "/", both servers lock the user into its home.
	Home string
}

// LoadFTPEnv returns the FTP test environment (defaults match deploy/ftp).
// The test is skipped, or in CI failed, when a server is not reachable.
func LoadFTPEnv(t testing.TB) FTPEnv {
	t.Helper()
	e := ftpEnvValues()
	stand.Require(t, stand.FTP, "run `make ftp-up`", func() error {
		return stand.Dial(e.A.Addr, e.A.TLSAddr, e.B.Addr)
	})
	return e
}

// FTPEnvUp tells whether the FTP test environment is running.
func FTPEnvUp() bool {
	e := ftpEnvValues()
	for _, addr := range []string{e.A.Addr, e.A.TLSAddr, e.B.Addr} {
		c, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			return false
		}
		c.Close()
	}
	return true
}

func ftpEnvValues() FTPEnv {
	return FTPEnv{
		A: FTPServer{
			Addr:    env("OCTO_TEST_FTP_A_ADDR", "127.0.0.1:19021"),
			TLSAddr: env("OCTO_TEST_FTP_A_TLS_ADDR", "127.0.0.1:19990"),
		},
		B:    FTPServer{Addr: env("OCTO_TEST_FTP_B_ADDR", "127.0.0.1:19022")},
		User: env("OCTO_TEST_FTP_USER", "octo"),
		Pass: env("OCTO_TEST_FTP_PASS", "octo-ftp-secret-0001"),
		CACert: env("OCTO_TEST_FTP_CA",
			filepath.Join(RepoRoot(), "deploy", "ftp", "certs", "public.crt")),
		Home: env("OCTO_TEST_FTP_HOME", "/"),
	}
}

// caPEM returns the certificate of A's TLS.
func (e FTPEnv) caPEM(t testing.TB) string {
	t.Helper()
	ca, err := os.ReadFile(e.CACert)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", e.CACert, err)
	}
	return string(ca)
}

// ConnInput builds connection.create params for a server of the
// environment; tls is "none", "explicit" or "implicit".
func (e FTPEnv) ConnInput(t testing.TB, name string, srv FTPServer, tls string) map[string]any {
	t.Helper()
	addr := srv.Addr
	if tls == "implicit" {
		addr = srv.TLSAddr
	}
	i := strings.LastIndex(addr, ":")
	port, err := strconv.Atoi(addr[i+1:])
	if err != nil {
		t.Fatalf("address %q: %v", addr, err)
	}
	settings := map[string]any{"host": addr[:i], "port": port, "user": e.User, "tls": tls}
	if tls != "none" {
		settings["caCert"] = e.caPEM(t)
	}
	return map[string]any{
		"name": name, "provider": "ftpserver",
		"settings": settings,
		"secrets":  map[string]any{"password": e.Pass},
	}
}

// CreateFTPConnection creates a connection to srv and returns its id.
func (b *Backend) CreateFTPConnection(t testing.TB, e FTPEnv, srv FTPServer, tls string) string {
	t.Helper()
	b.TrackSecret(e.Pass)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", e.ConnInput(t, "ftp-"+tls, srv, tls), &c); err != nil {
		t.Fatalf("connection.create(ftp %s %s): %v", srv.Addr, tls, err)
	}
	return c.ID
}

// ftpFiles opens the login folder of an environment server directly (not
// through the backend), to set up and check what the tests expect there.
func (e FTPEnv) ftpFiles(t *testing.T, srv FTPServer) source.Files {
	t.Helper()
	i := strings.LastIndex(srv.Addr, ":")
	port, err := strconv.Atoi(srv.Addr[i+1:])
	if err != nil {
		t.Fatal(err)
	}
	p := ftpkind.NewServer("itest-ftp", source.Info{})
	reg, err := source.NewRegistry([]source.Kind{ftpkind.Kind{}}, p)
	if err != nil {
		t.Fatal(err)
	}
	rt := ftpx.NewRuntime(reg)
	t.Cleanup(func() { _ = rt.Close() })
	raw, err := json.Marshal(ftpkind.Settings{Host: srv.Addr[:i], Port: port, User: e.User,
		TLS: ftpkind.TLSNone})
	if err != nil {
		t.Fatal(err)
	}
	f, err := rt.Files(Ctx(t), source.Target{Provider: p, Settings: raw,
		Secrets: map[string]creds.Secret{ftpkind.SecretPassword: creds.NewSecret(e.Pass)}})
	if err != nil {
		t.Fatalf("Files(%s): %v", srv.Addr, err)
	}
	return f
}

// ftpScratch makes a new folder in the login folder of f, removed after the
// test, and returns its name.
func ftpScratch(t *testing.T, f source.Files) string {
	t.Helper()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "itest-" + hex.EncodeToString(b)
	if err := f.Mkdir(Ctx(t), name); err != nil {
		t.Fatalf("Mkdir(%s): %v", name, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		// This private fixture has no other writers. Remove it after the test
		// even when the production provider refuses recursive deletion.
		if err := fsops.RemoveAll(ctx, struct{ source.Files }{f}, name, nil); err != nil {
			t.Errorf("RemoveAll(%s): %v", name, err)
		}
	})
	return name
}

func ftpPut(t *testing.T, f source.Files, p, content string) {
	t.Helper()
	if err := f.Mkdir(Ctx(t), source.ParentPath(p)); err != nil {
		t.Fatalf("Mkdir(%s): %v", source.ParentPath(p), err)
	}
	if err := f.Remove(Ctx(t), p); err != nil && !errors.Is(err, source.ErrNotFound) {
		t.Fatalf("clear fixture %s: %v", p, err)
	}
	if err := f.Write(Ctx(t), p, strings.NewReader(content)); err != nil {
		t.Fatalf("Write(%s): %v", p, err)
	}
}

func ftpGet(t *testing.T, f source.Files, p string) string {
	t.Helper()
	r, err := f.Open(Ctx(t), p, 0)
	if err != nil {
		t.Fatalf("Open(%s): %v", p, err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(data)
}

// ftpTree lists the files under dir as path → content.
func ftpTree(t *testing.T, f source.Files, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := fsops.Walk(Ctx(t), f, dir, func(e source.Entry) error {
		if !e.IsDir {
			out[strings.TrimPrefix(e.Path, dir+"/")] = ftpGet(t, f, e.Path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Walk(%s): %v", dir, err)
	}
	return out
}

func localTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", dir, err)
	}
	return out
}

func ftpEP(conn, path string) map[string]any {
	return map[string]any{"type": "connection", "connectionId": conn, "prefix": path}
}

// ftpSource is what the tests sync: names with spaces and Cyrillic, a hidden
// file, a nested folder and a file larger than rclone's buffers.
func ftpSource() map[string]string {
	return map[string]string{
		"a.txt":            "alpha",
		"b.txt":            "bravo",
		"sub/c.txt":        "charlie",
		".hidden":          "hidden",
		"папка/файл 1.txt": "юникод",
		"big.bin":          strings.Repeat("0123456789abcdef", 1<<16),
	}
}
