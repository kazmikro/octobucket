//go:build integration || realprovider

package itest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/itest/stand"
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/sftpx"
	"octobucket/backend/internal/source"
)

// SFTPEnv is the SFTP test environment (deploy/sftp): two OpenSSH servers
// with the same user and different host keys, sftp-a (Ed25519 and RSA) and
// sftp-b (Ed25519 and ECDSA).
type SFTPEnv struct {
	A, B       string // host:port
	User, Pass string
	// KeyPass is the passphrase of the encrypted client keys.
	KeyPass string
	// Keys is the folder of the host and client keys (make sftp-keys).
	Keys string
	// Home is the folder the user logs into, the same on both servers.
	Home string
}

// LoadSFTPEnv returns the SFTP test environment (defaults match
// deploy/sftp). The test is skipped, or in CI failed, when a server is not
// reachable.
func LoadSFTPEnv(t testing.TB) SFTPEnv {
	t.Helper()
	e := SFTPEnv{
		A:       env("OCTO_TEST_SFTP_A_ADDR", "127.0.0.1:19222"),
		B:       env("OCTO_TEST_SFTP_B_ADDR", "127.0.0.1:19223"),
		User:    env("OCTO_TEST_SFTP_USER", "octo"),
		Pass:    env("OCTO_TEST_SFTP_PASS", "octo-sftp-secret-0001"),
		KeyPass: env("OCTO_TEST_SFTP_KEY_PASS", "octo-key-pass-0001"),
		Keys:    env("OCTO_TEST_SFTP_KEYS", filepath.Join(RepoRoot(), "deploy", "sftp", "keys")),
	}
	e.Home = env("OCTO_TEST_SFTP_HOME", "/home/"+e.User)
	stand.Require(t, stand.SFTP, "run `make sftp-up`", func() error { return stand.Dial(e.A, e.B) })
	return e
}

// HostKey is a public host key of the environment (host_a_ed25519, …) as a
// pin field sends it: the line of the key file, without a fingerprint.
func (e SFTPEnv) HostKey(t testing.TB, name string) map[string]any {
	t.Helper()
	pub, err := os.ReadFile(filepath.Join(e.Keys, name+".pub"))
	if err != nil {
		t.Fatalf("ReadFile(%s.pub): %v (make sftp-keys)", name, err)
	}
	return map[string]any{"value": strings.TrimSpace(string(pub))}
}

// Fingerprint is the fingerprint of a host key of the environment, as the
// backend computes it.
func (e SFTPEnv) Fingerprint(t testing.TB, name string) string {
	t.Helper()
	pin, err := sftpkind.NormalizePin(&source.Pin{Value: e.HostKey(t, name)["value"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	return pin.Fingerprint
}

// ClientKey is the path of a client key of the environment.
func (e SFTPEnv) ClientKey(name string) string { return filepath.Join(e.Keys, name) }

// hostKeyOf names the Ed25519 host key of a server of the environment.
func (e SFTPEnv) hostKeyOf(addr string) string {
	if addr == e.B {
		return "host_b_ed25519"
	}
	return "host_a_ed25519"
}

func splitAddr(t testing.TB, addr string) (string, int) {
	t.Helper()
	i := strings.LastIndex(addr, ":")
	port, err := strconv.Atoi(addr[i+1:])
	if err != nil {
		t.Fatalf("address %q: %v", addr, err)
	}
	return addr[:i], port
}

// ConnInput builds connection.create params for a server of the environment
// that log in with the password and trust the server's Ed25519 host key.
func (e SFTPEnv) ConnInput(t testing.TB, name, addr string) map[string]any {
	t.Helper()
	host, port := splitAddr(t, addr)
	return map[string]any{
		"name": name, "provider": "sftpserver",
		"settings": map[string]any{"host": host, "port": port, "user": e.User,
			"hostKey": e.HostKey(t, e.hostKeyOf(addr))},
		"secrets": map[string]any{"password": e.Pass},
	}
}

// CreateSFTPConnection creates a connection to addr and returns its id.
func (b *Backend) CreateSFTPConnection(t testing.TB, e SFTPEnv, addr string) string {
	t.Helper()
	b.TrackSecret(e.Pass)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", e.ConnInput(t, "sftp-"+addr, addr), &c); err != nil {
		t.Fatalf("connection.create(sftp %s): %v", addr, err)
	}
	return c.ID
}

// sftpFiles opens the login folder of a server of the environment directly
// (not through the backend), to set up and check what the tests expect there.
func (e SFTPEnv) sftpFiles(t *testing.T, addr string) source.Files {
	t.Helper()
	host, port := splitAddr(t, addr)
	pin, err := sftpkind.NormalizePin(&source.Pin{Value: e.HostKey(t, e.hostKeyOf(addr))["value"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	p := sftpkind.NewServer("itest-sftp", source.Info{})
	reg, err := source.NewRegistry([]source.Kind{sftpkind.Kind{}}, p)
	if err != nil {
		t.Fatal(err)
	}
	rt := sftpx.NewRuntime(reg)
	t.Cleanup(func() { _ = rt.Close() })
	raw, err := json.Marshal(sftpkind.Settings{Host: host, Port: port, User: e.User, HostKey: pin})
	if err != nil {
		t.Fatal(err)
	}
	f, err := rt.Files(Ctx(t), source.Target{Provider: p, Settings: raw,
		Secrets: map[string]creds.Secret{sftpkind.SecretPassword: creds.NewSecret(e.Pass)}})
	if err != nil {
		t.Fatalf("Files(%s): %v", addr, err)
	}
	return f
}
