//go:build integration

package sftpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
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

	"github.com/pkg/sftp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/itest/stand"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/source/sourcetest"
)

// The SFTP test environment (deploy/sftp, make sftp-up): sftp-a with an
// Ed25519 and an RSA host key, sftp-b with other Ed25519 and ECDSA keys.
type stands struct {
	a, b sftpkind.Settings
	keys string
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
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

func servers(t testing.TB) stands {
	t.Helper()
	aHost, aPort := hostPort(t, "OCTO_TEST_SFTP_A_ADDR", "127.0.0.1:19222")
	bHost, bPort := hostPort(t, "OCTO_TEST_SFTP_B_ADDR", "127.0.0.1:19223")
	stand.Require(t, stand.SFTP, "run `make sftp-up`", func() error {
		return stand.Dial(net.JoinHostPort(aHost, strconv.Itoa(aPort)), net.JoinHostPort(bHost, strconv.Itoa(bPort)))
	})
	_, file, _, _ := runtime.Caller(0)
	keys := getenv("OCTO_TEST_SFTP_KEYS", filepath.Join(filepath.Dir(file), "..", "..", "..", "deploy", "sftp", "keys"))
	user := getenv("OCTO_TEST_SFTP_USER", "octo")
	s := stands{
		a:    sftpkind.Settings{Host: aHost, Port: aPort, User: user},
		b:    sftpkind.Settings{Host: bHost, Port: bPort, User: user},
		keys: keys,
	}
	s.a.HostKey = s.hostKey(t, "host_a_ed25519")
	s.b.HostKey = s.hostKey(t, "host_b_ed25519")
	return s
}

// hostKey is the pin of a host key of the stand.
func (s stands) hostKey(t testing.TB, name string) *source.Pin {
	t.Helper()
	pub, err := os.ReadFile(filepath.Join(s.keys, name+".pub"))
	if err != nil {
		t.Fatalf("ReadFile(%s.pub): %v (make sftp-keys)", name, err)
	}
	pin, err := sftpkind.NormalizePin(&source.Pin{Value: string(pub)})
	if err != nil {
		t.Fatal(err)
	}
	return pin
}

func (s stands) clientKey(t testing.TB, name string) creds.Secret {
	t.Helper()
	key, err := os.ReadFile(filepath.Join(s.keys, name))
	if err != nil {
		t.Fatalf("ReadFile(%s): %v (make sftp-keys)", name, err)
	}
	return creds.NewSecret(string(key))
}

func password() creds.Secret {
	return creds.NewSecret(getenv("OCTO_TEST_SFTP_PASS", "octo-sftp-secret-0001"))
}

func keyPass() creds.Secret {
	return creds.NewSecret(getenv("OCTO_TEST_SFTP_KEY_PASS", "octo-key-pass-0001"))
}

func newRuntime(t testing.TB) (*Runtime, source.Provider) {
	t.Helper()
	p := sftpkind.NewServer("sftpserver-test", source.Info{})
	reg, err := source.NewRegistry([]source.Kind{sftpkind.Kind{}}, p)
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime(reg)
	t.Cleanup(func() { _ = rt.Close() })
	return rt, p
}

func targetOf(t testing.TB, p source.Provider, s sftpkind.Settings, secrets map[string]creds.Secret) source.Target {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return source.Target{Provider: p, Settings: raw, Secrets: secrets}
}

func withPassword() map[string]creds.Secret {
	return map[string]creds.Secret{sftpkind.SecretPassword: password()}
}

func randomName(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// scratch makes a new folder in the login folder of s, removed after the
// test; it returns the settings of a connection rooted in it.
func scratch(t *testing.T, rt *Runtime, p source.Provider, s sftpkind.Settings) sftpkind.Settings {
	t.Helper()
	ctx := context.Background()
	home, err := rt.Files(ctx, targetOf(t, p, s, withPassword()))
	if err != nil {
		t.Fatalf("Files(%s) = %v", s.Addr(), err)
	}
	name := randomName("itest-")
	if err := home.Mkdir(ctx, name); err != nil {
		t.Fatalf("Mkdir(%s) = %v", name, err)
	}
	f, ok := home.(*files)
	if !ok {
		t.Fatalf("Files() = %T, want *files", home)
	}
	s.Root = strings.TrimSuffix(f.base, "/") + "/" + name
	t.Cleanup(func() {
		if err := f.do(context.Background(), func(c *sftp.Client) error { return c.RemoveAll(s.Root) }); err != nil {
			t.Errorf("clean fixture: %v", err)
		}
	})
	return s
}

// chmod sets the mode of a folder of the server, for the read-only folder of
// the contract.
func chmod(t *testing.T, rt *Runtime, p source.Provider, s sftpkind.Settings, mode os.FileMode) {
	t.Helper()
	f, err := rt.Files(context.Background(), targetOf(t, p, s, withPassword()))
	if err != nil {
		t.Fatal(err)
	}
	fs, ok := f.(*files)
	if !ok {
		t.Fatalf("Files() = %T, want *files", f)
	}
	if err := fs.do(context.Background(), func(c *sftp.Client) error { return c.Chmod(fs.base, mode) }); err != nil {
		t.Fatalf("Chmod(%s, %v) = %v", fs.base, mode, err)
	}
}

func TestFilesContract(t *testing.T) {
	srv := servers(t)
	for name, s := range map[string]sftpkind.Settings{"a": srv.a, "b": srv.b} {
		t.Run(name, func(t *testing.T) {
			rt, p := newRuntime(t)
			sourcetest.RunFiles(t, func(t *testing.T) source.Files {
				f, err := rt.Files(context.Background(), targetOf(t, p, scratch(t, rt, p, s), withPassword()))
				if err != nil {
					t.Fatalf("Files() = %v", err)
				}
				return f
			}, sourcetest.WithEmptyDirectoryRemovalOnly(), sourcetest.WithSameRoot(func(t *testing.T, f source.Files) source.Files {
				fs, ok := f.(*files)
				if !ok {
					t.Fatalf("Files() = %T, want *files", f)
				}
				other := *fs
				return &other
			}), sourcetest.WithDenied(func(t *testing.T) source.Files {
				denied := scratch(t, rt, p, s)
				chmod(t, rt, p, denied, 0o555)
				t.Cleanup(func() { chmod(t, rt, p, denied, 0o755) })
				f, err := rt.Files(context.Background(), targetOf(t, p, denied, withPassword()))
				if err != nil {
					t.Fatalf("Files() = %v", err)
				}
				return f
			}), sourcetest.WithLock(func(t *testing.T, f source.Files) {
				fs, ok := f.(*files)
				if !ok {
					t.Fatalf("Files() = %T, want *files", f)
				}
				setMode := func(mode os.FileMode) {
					err := fs.do(context.Background(), func(c *sftp.Client) error { return c.Chmod(fs.base, mode) })
					if err != nil {
						t.Fatalf("Chmod(%s, %v) = %v", fs.base, mode, err)
					}
				}
				setMode(0o555)
				t.Cleanup(func() { setMode(0o755) })
			}), sourcetest.WithSymlink(func(t *testing.T, f source.Files, link, target string) {
				fs, ok := f.(*files)
				if !ok {
					t.Fatalf("Files() = %T, want *files", f)
				}
				abs := path.Join(fs.base, link)
				if err := fs.do(context.Background(), func(c *sftp.Client) error { return c.Symlink(target, abs) }); err != nil {
					t.Fatalf("Symlink(%s, %s) = %v", target, abs, err)
				}
			}))
		})
	}
}

// The core reaches the files of the kind as source.Objects through fsops.
func TestObjectsContract(t *testing.T) {
	srv := servers(t)
	rt, p := newRuntime(t)
	sourcetest.RunObjects(t, func(t *testing.T) source.Objects {
		target := targetOf(t, p, scratch(t, rt, p, srv.a), withPassword())
		return fsops.NewObjects(func(ctx context.Context) (source.Files, error) {
			return rt.Files(ctx, target)
		})
	}, sourcetest.WithEmptyDirectoryRemovalOnly(), sourcetest.WithSinglePage(), sourcetest.WithPathKeys())
}

// What a write over a file keeps besides the content, and the way around a
// server that does not replace in one step.
func TestWriteReplaces(t *testing.T) {
	srv := servers(t)
	rt, p := newRuntime(t)
	open := func(t *testing.T, s sftpkind.Settings) *files {
		t.Helper()
		f, err := rt.Files(context.Background(), targetOf(t, p, s, withPassword()))
		if err != nil {
			t.Fatalf("Files() = %v", err)
		}
		fs, ok := f.(*files)
		if !ok {
			t.Fatalf("Files() = %T, want *files", f)
		}
		return fs
	}
	write := func(t *testing.T, f *files, name, data string) {
		t.Helper()
		if err := f.Write(t.Context(), name, strings.NewReader(data)); err != nil {
			t.Fatalf("Write(%s) = %v", name, err)
		}
	}
	on := func(t *testing.T, f *files, fn func(c *sftp.Client) error) {
		t.Helper()
		if err := f.do(t.Context(), fn); err != nil {
			t.Fatal(err)
		}
	}
	wantContent := func(t *testing.T, f *files, name, want string) {
		t.Helper()
		r, err := f.Open(t.Context(), name, 0)
		if err != nil {
			t.Fatalf("Open(%s) = %v", name, err)
		}
		defer r.Close()
		if got, err := io.ReadAll(r); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	wantNames := func(t *testing.T, f *files, want ...string) {
		t.Helper()
		es, err := f.List(t.Context(), "")
		if err != nil {
			t.Fatalf("List() = %v", err)
		}
		var got []string
		for _, e := range es {
			got = append(got, e.Name())
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("List() = %q, want %q", got, want)
		}
	}

	t.Run("keeps the mode", func(t *testing.T) {
		f := open(t, scratch(t, rt, p, srv.a))
		write(t, f, "a.txt", "old")
		on(t, f, func(c *sftp.Client) error { return c.Chmod(f.base+"/a.txt", 0o600) })
		write(t, f, "a.txt", "new")
		wantContent(t, f, "a.txt", "new")
		on(t, f, func(c *sftp.Client) error {
			fi, err := c.Stat(f.base + "/a.txt")
			if err == nil && fi.Mode().Perm() != 0o600 {
				t.Errorf("mode after the write = %v, want %v", fi.Mode().Perm(), os.FileMode(0o600))
			}
			return err
		})
	})
	t.Run("writes through a symbolic link", func(t *testing.T) {
		f := open(t, scratch(t, rt, p, srv.a))
		write(t, f, "real.txt", "old")
		on(t, f, func(c *sftp.Client) error { return c.Symlink("real.txt", f.base+"/link.txt") })
		write(t, f, "link.txt", "new")
		wantContent(t, f, "real.txt", "new")
		on(t, f, func(c *sftp.Client) error {
			fi, err := c.Lstat(f.base + "/link.txt")
			if err == nil && fi.Mode()&os.ModeSymlink == 0 {
				t.Errorf("link.txt after the write = %v, want the symbolic link kept", fi.Mode())
			}
			return err
		})
		wantNames(t, f, "link.txt", "real.txt")
	})
	// The plain rename of the stand refuses an existing file, as the
	// servers without the POSIX rename do.
	t.Run("without the POSIX rename", func(t *testing.T) {
		f := open(t, scratch(t, rt, p, srv.a))
		write(t, f, "a.txt", "old")
		write(t, f, "new.txt", "new")
		on(t, f, func(c *sftp.Client) error {
			if err := c.Rename(f.base+"/new.txt", f.base+"/a.txt"); err == nil {
				t.Error("Rename(onto a.txt) = nil, want the stand to refuse an existing file")
			}
			return nil
		})
		if err := f.swap(t.Context(), f.base+"/new.txt", f.base+"/a.txt"); err != nil {
			t.Fatalf("swap(new.txt, a.txt) = %v", err)
		}
		wantContent(t, f, "a.txt", "new")
		wantNames(t, f, "a.txt")
	})
	t.Run("a replacement in steps that fails puts the file back", func(t *testing.T) {
		f := open(t, scratch(t, rt, p, srv.a))
		write(t, f, "a.txt", "old")
		err := f.swap(t.Context(), f.base+"/missing.tmp", f.base+"/a.txt")
		var displaced *source.DisplacedError
		if !errors.Is(err, source.ErrNotFound) || errors.As(err, &displaced) {
			t.Errorf("swap(a file that is not there, a.txt) = %v, want %v", err, source.ErrNotFound)
		}
		wantContent(t, f, "a.txt", "old")
		wantNames(t, f, "a.txt")
	})
	t.Run("a canceled replacement in steps is finished", func(t *testing.T) {
		f := open(t, scratch(t, rt, p, srv.a))
		write(t, f, "a.txt", "old")
		write(t, f, "new.txt", "new")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := f.swap(ctx, f.base+"/new.txt", f.base+"/a.txt"); err != nil {
			t.Fatalf("swap(new.txt, a.txt) = %v", err)
		}
		wantContent(t, f, "a.txt", "new")
		wantNames(t, f, "a.txt")
	})
}

func TestTest(t *testing.T) {
	srv := servers(t)
	rt, p := newRuntime(t)
	pinned := func(s sftpkind.Settings, pin *source.Pin) sftpkind.Settings {
		s.HostKey = pin
		return s
	}
	unpinned := pinned(srv.a, nil)
	missingRoot, fileRoot := srv.a, scratch(t, rt, p, srv.a)
	missingRoot.Root = "/no-such-folder"
	f, err := rt.Files(context.Background(), targetOf(t, p, fileRoot, withPassword()))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Write(context.Background(), "file", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	fileRoot.Root += "/file"
	unreachable := srv.a
	unreachable.Port = 1
	key := func(name string, pass creds.Secret) map[string]creds.Secret {
		return map[string]creds.Secret{sftpkind.SecretPrivateKey: srv.clientKey(t, name), sftpkind.SecretPassphrase: pass}
	}
	tests := []struct {
		name        string
		give        sftpkind.Settings
		giveSecrets map[string]creds.Secret
		wantKind    string
		wantDetail  string
	}{
		{name: "password", give: srv.a, giveSecrets: withPassword()},
		{name: "openssh key", give: srv.a, giveSecrets: key("client_ed25519", creds.Secret{})},
		{name: "openssh key with passphrase", give: srv.a, giveSecrets: key("client_ed25519_pass", keyPass())},
		{name: "pem rsa key", give: srv.b, giveSecrets: key("client_rsa_pem", creds.Secret{})},
		{name: "pem ecdsa key with passphrase", give: srv.b, giveSecrets: key("client_ecdsa_pem_pass", keyPass())},
		{name: "key refused, then the password", give: srv.a, giveSecrets: map[string]creds.Secret{
			sftpkind.SecretPrivateKey: srv.clientKey(t, "host_b_ecdsa"), sftpkind.SecretPassword: password()}},
		// A client offering the default algorithms gets the Ed25519 key of
		// sftp-a: with the RSA key pinned it works only offering RSA alone.
		{name: "the rsa key of a pinned", give: pinned(srv.a, srv.hostKey(t, "host_a_rsa")), giveSecrets: withPassword()},
		{name: "the ecdsa key of b pinned", give: pinned(srv.b, srv.hostKey(t, "host_b_ecdsa")), giveSecrets: withPassword()},
		{name: "passphrase missing", give: srv.a, giveSecrets: key("client_ed25519_pass", creds.Secret{}),
			wantKind: rpc.KindValidation, wantDetail: sftpkind.ProblemPassphraseRequired},
		{name: "passphrase wrong", give: srv.a, giveSecrets: key("client_ecdsa_pem_pass", creds.NewSecret("wrong")),
			wantKind: rpc.KindValidation, wantDetail: sftpkind.ProblemPassphraseWrong},
		{name: "not a key", give: srv.a, giveSecrets: key("host_a_ed25519.pub", creds.Secret{}),
			wantKind: rpc.KindValidation, wantDetail: sftpkind.ProblemKeyInvalid},
		{name: "no credentials", give: srv.a, giveSecrets: nil,
			wantKind: rpc.KindValidation, wantDetail: sftpkind.ProblemCredentialRequired},
		{name: "wrong password", give: srv.a,
			giveSecrets: map[string]creds.Secret{sftpkind.SecretPassword: creds.NewSecret("wrong")}, wantKind: rpc.KindAuth},
		{name: "unpinned", give: unpinned, giveSecrets: withPassword(),
			wantKind: rpc.KindUntrusted, wantDetail: source.ProblemIdentityUnknown},
		{name: "another key of the pinned type", give: pinned(srv.b, srv.a.HostKey), giveSecrets: withPassword(),
			wantKind: rpc.KindUntrusted, wantDetail: source.ProblemIdentityChanged},
		{name: "no key of the pinned type", give: pinned(srv.b, srv.hostKey(t, "host_a_rsa")), giveSecrets: withPassword(),
			wantKind: rpc.KindUntrusted, wantDetail: source.ProblemIdentityChanged},
		{name: "missing root", give: missingRoot, giveSecrets: withPassword(),
			wantKind: rpc.KindNotFound, wantDetail: source.ProblemRootNotFound},
		{name: "root is a file", give: fileRoot, giveSecrets: withPassword(),
			wantKind: rpc.KindValidation, wantDetail: source.ProblemRootNotDir},
		{name: "unreachable", give: unreachable, giveSecrets: withPassword(), wantKind: rpc.KindNetwork},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := rt.Test(context.Background(), targetOf(t, p, tt.give, tt.giveSecrets))
			if tt.wantKind == "" {
				if err != nil {
					t.Fatalf("Test() = %v", err)
				}
				if res.BucketCount != nil || len(res.Features) == 0 || len(res.Warnings) != 0 {
					t.Errorf("TestResult = %+v, want no bucket count, the matrix and no warnings", res)
				}
				return
			}
			var re *rpc.Error
			if !errors.As(err, &re) || re.Data == nil || re.Data.Kind != tt.wantKind || re.Data.Detail != tt.wantDetail {
				t.Errorf("Test() = %v, want kind %s detail %q", err, tt.wantKind, tt.wantDetail)
			}
			for _, s := range []string{password().Reveal(), keyPass().Reveal()} {
				if err != nil && strings.Contains(err.Error(), s) {
					t.Errorf("Test() error carries a secret: %v", err)
				}
			}
		})
	}
}

// Without a pin the server is refused before the login with the key to
// trust; the pin is the one ssh-keygen shows for the host key file.
func TestTrustOnFirstUse(t *testing.T) {
	srv := servers(t)
	rt, p := newRuntime(t)
	unpinned := srv.a
	unpinned.HostKey = nil
	_, err := rt.Files(context.Background(), targetOf(t, p, unpinned, withPassword()))
	var re *rpc.Error
	if !errors.As(err, &re) || re.Data == nil || re.Data.Detail != source.ProblemIdentityUnknown ||
		re.Data.Field != sftpkind.FieldHostKey {
		t.Fatalf("Files(unpinned) = %v, want untrusted %s on %s", err, source.ProblemIdentityUnknown, sftpkind.FieldHostKey)
	}
	got, ok := re.Data.Params["pin"].(source.Pin)
	if !ok || got != *srv.a.HostKey {
		t.Errorf("params.pin = %+v, want the Ed25519 host key of sftp-a %+v", re.Data.Params["pin"], *srv.a.HostKey)
	}
	if _, err := rt.Remote(context.Background(), targetOf(t, p, unpinned, withPassword()), source.Location{}); !errors.As(err, &re) ||
		re.Data.Detail != source.ProblemIdentityUnknown {
		t.Errorf("Remote(unpinned) = %v, want %s", err, source.ProblemIdentityUnknown)
	}
}

// rcloneRun runs rclone on the remote rm as X:, with its files written to a
// folder of the test as the core writes them.
func rcloneRun(t *testing.T, rm source.Remote, wantOK bool, args ...string) string {
	t.Helper()
	bin, err := rclone.Find(context.Background(), "")
	if err != nil {
		t.Skipf("rclone not found: %v", err)
	}
	env := os.Environ()
	for k, v := range rm.Config {
		env = append(env, "RCLONE_CONFIG_X_"+k+"="+v)
	}
	dir := t.TempDir()
	for _, f := range rm.Files {
		path := filepath.Join(dir, f.Option)
		if err := os.WriteFile(path, []byte(f.Content), 0o600); err != nil {
			t.Fatal(err)
		}
		env = append(env, "RCLONE_CONFIG_X_"+f.Option+"="+path)
	}
	cmd := exec.Command(bin.Path, append(append([]string{}, args...),
		"--config", "", "--retries", "1", "--low-level-retries", "1", "-vv")...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if (err == nil) != wantOK {
		t.Fatalf("rclone %s: %v, want success %v\n%s", strings.Join(args, " "), err, wantOK, out)
	}
	// What rclone logs with -vv has the obscured values, which the core
	// scrubs from its reports; never the secrets themselves.
	for _, s := range []creds.Secret{password(), keyPass()} {
		if strings.Contains(string(out), s.Reveal()) {
			t.Errorf("rclone output carries a secret")
		}
	}
	if strings.Contains(string(out), "Running remote command") {
		t.Errorf("rclone ran commands on the server:\n%s", out)
	}
	return string(out)
}

// The remote works in rclone with a password and with a key and its
// passphrase: what Files wrote, rclone lists, and what rclone writes, Files
// reads, with the times rclone sets. rclone checks the host key itself:
// pointed at another server it refuses it.
func TestRemoteWithRclone(t *testing.T) {
	srv := servers(t)
	tests := []struct {
		name    string
		give    sftpkind.Settings
		secrets map[string]creds.Secret
	}{
		{"password", srv.a, withPassword()},
		{"key with passphrase", srv.b, map[string]creds.Secret{
			sftpkind.SecretPrivateKey: srv.clientKey(t, "client_ed25519_pass"), sftpkind.SecretPassphrase: keyPass()}},
		{"the rsa host key pinned", func() sftpkind.Settings { s := srv.a; s.HostKey = srv.hostKey(t, "host_a_rsa"); return s }(),
			withPassword()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			rt, p := newRuntime(t)
			s := scratch(t, rt, p, tt.give)
			tgt := targetOf(t, p, s, tt.secrets)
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
			if got := rcloneRun(t, rm, true, "lsf", "X:"+rm.Path); !strings.Contains(got, ".hidden") {
				t.Errorf("rclone lsf = %q, want .hidden", got)
			}
			local := filepath.Join(t.TempDir(), "up.txt")
			if err := os.WriteFile(local, []byte("from rclone"), 0o600); err != nil {
				t.Fatal(err)
			}
			rcloneRun(t, rm, true, "copyto", local, "X:"+rm.Path+"/up.txt")
			e, err := f.Stat(ctx, "sub/up.txt")
			if err != nil || e.Size != int64(len("from rclone")) {
				t.Fatalf("Stat(sub/up.txt) = %+v, %v", e, err)
			}
			fi, _ := os.Stat(local)
			if d := e.ModTime.Sub(fi.ModTime()); d < -2*time.Second || d > 2*time.Second {
				t.Errorf("ModTime = %v, want the local %v (rclone sets it)", e.ModTime, fi.ModTime())
			}

			// The server presents another key than known hosts has: the
			// Ed25519 key of the other server stands for the pinned one.
			if tt.give.HostKey.Value != srv.a.HostKey.Value && tt.give.HostKey.Value != srv.b.HostKey.Value {
				return
			}
			other := srv.a.HostKey
			if tt.give.HostKey.Value == srv.a.HostKey.Value {
				other = srv.b.HostKey
			}
			changed := rm
			changed.Files = slices.Clone(rm.Files)
			for i, f := range changed.Files {
				if f.Option == "KNOWN_HOSTS_FILE" {
					changed.Files[i].Content = strings.Replace(f.Content, tt.give.HostKey.Value, other.Value, 1)
				}
			}
			if out := rcloneRun(t, changed, false, "lsf", "X:"); !strings.Contains(out, "knownhosts: key mismatch") {
				t.Errorf("rclone with another key in known hosts: %s, want a mismatch", out)
			}
		})
	}
}

// Without the pinned key in known hosts rclone does not take the server: an
// empty file is an unknown host, not one to accept.
func TestRcloneRefusesAnUnknownHost(t *testing.T) {
	srv := servers(t)
	rt, p := newRuntime(t)
	rm, err := rt.Remote(context.Background(), targetOf(t, p, srv.a, withPassword()), source.Location{})
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range rm.Files {
		if f.Option == "KNOWN_HOSTS_FILE" {
			rm.Files[i].Content = ""
		}
	}
	if out := rcloneRun(t, rm, false, "lsf", "X:"); !strings.Contains(out, "knownhosts: key is unknown") {
		t.Errorf("rclone with empty known hosts: %s, want the key unknown", out)
	}
}

// A pool opens at most maxConns sessions: a call beyond waits for one to come
// back or for its context; a download canceled halfway leaves the pool usable.
func TestPoolLimitsAndCancel(t *testing.T) {
	ctx := context.Background()
	srv := servers(t)
	rt, p := newRuntime(t)
	s := scratch(t, rt, p, srv.a)
	f, err := rt.Files(ctx, targetOf(t, p, s, withPassword()))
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
	srv := servers(t)
	rt, p := newRuntime(t)
	s := scratch(t, rt, p, srv.a)
	target, other := targetOf(t, p, s, withPassword()), targetOf(t, p, s, withPassword())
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
	if _, err := realPath(ctx, busy, "."); err != nil {
		t.Errorf("a request on the session in use during Forget = %v", err)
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
