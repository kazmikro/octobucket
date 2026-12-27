package sftpx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/source"
)

func TestMapErr(t *testing.T) {
	status := func(code uint32) error { return &sftp.StatusError{Code: code} }
	tests := []struct {
		name string
		give error
		want error
	}{
		{"not exist", &os.PathError{Op: "open", Path: "/x", Err: os.ErrNotExist}, source.ErrNotFound},
		{"permission", os.ErrPermission, source.ErrPermission},
		{"no such path", status(fxNoSuchPath), source.ErrNotFound},
		{"write protect", status(fxWriteProtect), source.ErrPermission},
		{"cannot delete", status(fxCannotDelete), source.ErrPermission},
		{"already exists", status(fxFileAlreadyExists), source.ErrExists},
		{"not empty", status(fxDirNotEmpty), source.ErrNotEmpty},
		{"failure", status(uint32(sftp.ErrSSHFxFailure)), nil},
		{"network", &net.OpError{Op: "read", Err: errors.New("reset")}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mapErr(tt.give)
			if tt.want == nil {
				for _, e := range []error{source.ErrNotFound, source.ErrPermission, source.ErrExists, source.ErrNotEmpty} {
					if errors.Is(got, e) {
						t.Errorf("mapErr(%v) = %v, want none of the errors of source", tt.give, got)
					}
				}
				return
			}
			if !errors.Is(got, tt.want) {
				t.Errorf("mapErr(%v) = %v, want %v", tt.give, got, tt.want)
			}
		})
	}
	if mapErr(nil) != nil {
		t.Error("mapErr(nil) != nil")
	}
}

// A session is reused after an answer of the server, not after a lost
// connection.
func TestHealthy(t *testing.T) {
	tests := []struct {
		give error
		want bool
	}{
		{nil, true},
		{&sftp.StatusError{Code: uint32(sftp.ErrSSHFxFailure)}, true},
		{fmt.Errorf("x: %w", source.ErrNotFound), true},
		{fs.ErrPermission, true},
		{&sftp.StatusError{Code: uint32(sftp.ErrSSHFxConnectionLost)}, false},
		{&net.OpError{Op: "read", Err: errors.New("reset")}, false},
		{context.Canceled, false},
	}
	for _, tt := range tests {
		if got := healthy(tt.give); got != tt.want {
			t.Errorf("healthy(%v) = %v, want %v", tt.give, got, tt.want)
		}
	}
}

func TestDialError(t *testing.T) {
	untrusted := source.CheckPin(sftpkind.FieldHostKey, nil, source.Pin{Value: "v", Fingerprint: "SHA256:x"})
	tests := []struct {
		name     string
		give     error
		wantKind string
	}{
		{"untrusted stays", untrusted, rpc.KindUntrusted},
		{"auth", fmt.Errorf("connect: %w", errors.New(
			"ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password]")), rpc.KindAuth},
		{"algorithms", &ssh.AlgorithmNegotiationError{What: "client to server cipher"}, rpc.KindProtocol},
		{"timeout", context.DeadlineExceeded, rpc.KindNetwork},
		{"refused", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, rpc.KindNetwork},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rpc.AsError(dialError(tt.give)).Kind(); got != tt.wantKind {
				t.Errorf("dialError(%v) kind = %s, want %s", tt.give, got, tt.wantKind)
			}
		})
	}
	if !errors.Is(dialError(context.Canceled), context.Canceled) {
		t.Error("dialError(canceled) is no longer canceled")
	}
}

// The line of known hosts is the one ssh (and rclone, through the same
// library) matches the server's address against: the host alone for port
// 22, [host]:port for any other.
func TestKnownHostsLine(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pin := sftpkind.PinOf(key)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	otherKey, _ := ssh.NewPublicKey(other)
	tests := []struct {
		host       string
		port       int
		wantPrefix string
	}{
		{"sftp.example.com", 22, "sftp.example.com ssh-ed25519 "},
		{"sftp.example.com", 2222, "[sftp.example.com]:2222 ssh-ed25519 "},
		{"192.0.2.1", 22, "192.0.2.1 ssh-ed25519 "},
		{"2001:db8::1", 22, "2001:db8::1 ssh-ed25519 "},
		{"2001:db8::1", 2222, "[2001:db8::1]:2222 ssh-ed25519 "},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s:%d", tt.host, tt.port), func(t *testing.T) {
			s := sftpkind.Settings{Host: tt.host, Port: tt.port, User: "u", HostKey: &pin}
			line, err := knownHostsLine(s)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(line, tt.wantPrefix) || !strings.HasSuffix(line, "\n") ||
				strings.Count(line, "\n") != 1 {
				t.Errorf("knownHostsLine() = %q, want one line starting %q", line, tt.wantPrefix)
			}
			path := filepath.Join(t.TempDir(), "known_hosts")
			if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
			check, err := knownhosts.New(path)
			if err != nil {
				t.Fatal(err)
			}
			addr := &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: tt.port}
			if err := check(s.Addr(), addr, key); err != nil {
				t.Errorf("known hosts refuse the pinned key: %v", err)
			}
			var ke *knownhosts.KeyError
			if err := check(s.Addr(), addr, otherKey); !errors.As(err, &ke) || len(ke.Want) == 0 {
				t.Errorf("known hosts with another key = %v, want a mismatch", err)
			}
			other := net.JoinHostPort(tt.host, "2200")
			if err := check(other, addr, key); !errors.As(err, &ke) || len(ke.Want) != 0 {
				t.Errorf("known hosts on another port = %v, want an unknown host", err)
			}
		})
	}
}

// Without a key and a password there is no way to log in; a key comes
// before the password.
func TestNewEndpoint(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyText := string(pem.EncodeToMemory(block))
	s := sftpkind.Settings{Host: "h", Port: 22, User: "u"}
	_, err = newEndpoint(s, nil)
	if re := rpc.AsError(err); re.Data == nil || re.Data.Detail != sftpkind.ProblemCredentialRequired {
		t.Errorf("newEndpoint(no secrets) = %v, want %s", err, sftpkind.ProblemCredentialRequired)
	}
	e, err := newEndpoint(s, map[string]creds.Secret{
		sftpkind.SecretPassword: creds.NewSecret("p"), sftpkind.SecretPrivateKey: creds.NewSecret(keyText),
	})
	if err != nil || len(e.auth) != 3 {
		t.Fatalf("newEndpoint(key and password) = %d methods, %v; want publickey, password, keyboard-interactive",
			len(e.auth), err)
	}
	_, err = newEndpoint(s, map[string]creds.Secret{sftpkind.SecretPrivateKey: creds.NewSecret("junk")})
	if re := rpc.AsError(err); re.Data == nil || re.Data.Detail != sftpkind.ProblemKeyInvalid {
		t.Errorf("newEndpoint(junk key) = %v, want %s", err, sftpkind.ProblemKeyInvalid)
	}
}

// fakeDialer opens sessions over pipes and counts them.
type fakeDialer struct {
	opened, closed int
	fail           error
	peers          []net.Conn
}

func (d *fakeDialer) dial(context.Context, endpoint) (*session, error) {
	if d.fail != nil {
		return nil, d.fail
	}
	a, b := net.Pipe()
	d.peers = append(d.peers, b)
	d.opened++
	return &session{tcp: closeCounter{Conn: a, closed: &d.closed}, usedAt: time.Now()}, nil
}

type closeCounter struct {
	net.Conn
	closed *int
}

func (c closeCounter) Close() error {
	*c.closed++
	return c.Conn.Close()
}

func fakePool(d *fakeDialer, alive func(context.Context, *session) bool) *pool {
	p := newPool(endpoint{settings: sftpkind.Settings{Root: "/base"}})
	p.dial = d.dial
	p.alive = alive
	return p
}

func always(context.Context, *session) bool { return true }

// A pool opens at most maxConns sessions: one more waits for one to come
// back or for its context; sessions come back and are reused, the one
// used last first; a broken or failed one is closed.
func TestPoolLimitsAndReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDialer{}
		p := fakePool(d, always)
		ctx := t.Context()
		var held []*session
		for range maxConns {
			s, err := p.get(ctx)
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, s)
		}
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if _, err := p.get(short); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("get() with every session in use = %v, want the deadline", err)
		}
		p.put(held[0], true)
		p.put(held[1], true)
		if s, err := p.get(ctx); err != nil || s != held[1] {
			t.Errorf("get() = %p, %v; want the session put back last", s, err)
		}
		held[2].abort()
		p.put(held[2], true)
		p.put(held[3], false)
		if d.closed != 2 || len(p.slots) != 2 {
			t.Errorf("after a broken and a failed session: %d closed, %d open; want 2 and 2", d.closed, len(p.slots))
		}
		if d.opened != maxConns {
			t.Errorf("sessions opened = %d, want %d", d.opened, maxConns)
		}
	})
}

// An idle session is checked before it is used again after idleCheck, and
// not used at all after idleMax.
func TestPoolIdleSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDialer{}
		var checks int
		dead := false
		p := fakePool(d, func(context.Context, *session) bool { checks++; return !dead })
		ctx := t.Context()
		s, _ := p.get(ctx)
		p.put(s, true)
		if again, _ := p.get(ctx); again != s || checks != 0 {
			t.Errorf("get() right after put = %p with %d checks, want the same session unchecked", again, checks)
		}
		p.put(s, true)
		time.Sleep(idleCheck + time.Second)
		if again, _ := p.get(ctx); again != s || checks != 1 {
			t.Errorf("get() after idleCheck = %p with %d checks, want the same session checked once", again, checks)
		}
		p.put(s, true)
		time.Sleep(idleCheck + time.Second)
		dead = true
		if again, _ := p.get(ctx); again == s || d.closed != 1 {
			t.Errorf("get() with a dead idle session = %p, %d closed; want a new one and the dead closed", again, d.closed)
		}
		dead = false
		s2, _ := p.get(ctx)
		p.put(s2, true)
		time.Sleep(idleMax + time.Second)
		if again, _ := p.get(ctx); again == s2 || d.closed != 2 {
			t.Errorf("get() after idleMax = %p, %d closed; want a new one and the stale closed", again, d.closed)
		}
	})
}

// A failed dial gives its slot back and is classified.
func TestPoolDialFails(t *testing.T) {
	d := &fakeDialer{fail: errors.New("ssh: handshake failed: ssh: unable to authenticate")}
	p := fakePool(d, always)
	_, err := p.get(t.Context())
	if rpc.AsError(err).Kind() != rpc.KindAuth || len(p.slots) != 0 {
		t.Errorf("get() = %v with %d open, want an auth error and no slot taken", err, len(p.slots))
	}
}

// Retiring ends the idle sessions and those put back later, but work under
// way still gets sessions; closing refuses them.
func TestPoolRetireAndClose(t *testing.T) {
	d := &fakeDialer{}
	p := fakePool(d, always)
	ctx := t.Context()
	idle, _ := p.get(ctx)
	busy, _ := p.get(ctx)
	p.put(idle, true)
	p.retire()
	if d.closed != 1 {
		t.Errorf("closed after retire = %d, want the idle session", d.closed)
	}
	p.put(busy, true)
	if d.closed != 2 || len(p.slots) != 0 {
		t.Errorf("after putting back into a retired pool: %d closed, %d open; want 2 and 0", d.closed, len(p.slots))
	}
	s, err := p.get(ctx)
	if err != nil {
		t.Fatalf("get() from a retired pool = %v, want a session", err)
	}
	p.put(s, true)
	p.close()
	if _, err := p.get(ctx); !errors.Is(err, errPoolClosed) {
		t.Errorf("get() from a closed pool = %v, want errPoolClosed", err)
	}
}

// The base folder is the root of the settings when there is one; the probe
// runs once.
func TestPoolProbe(t *testing.T) {
	d := &fakeDialer{}
	p := fakePool(d, always)
	for range 2 {
		base, err := p.probe(t.Context())
		if err != nil || base != "/base" {
			t.Fatalf("probe() = %q, %v; want /base", base, err)
		}
	}
	if d.opened != 1 || len(p.idle) != 1 {
		t.Errorf("probe() twice: %d sessions opened, %d idle; want 1 and 1", d.opened, len(p.idle))
	}
}
