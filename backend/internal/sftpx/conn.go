// Package sftpx talks SFTP for the sftp kind: connection tests, the files of
// a connection (source.Files) and rclone remotes for sync jobs.
package sftpx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/source"
)

// handshakeTimeout bounds connecting, the key exchange and the login.
const handshakeTimeout = 20 * time.Second

// errProbeDone ends the handshake of a probe for the host key.
var errProbeDone = errors.New("host key read")

// endpoint is all a dial needs.
type endpoint struct {
	settings sftpkind.Settings
	auth     []ssh.AuthMethod
}

// newEndpoint reads the credentials of a target. A key comes before the
// password, as with ssh: the key is offered first, the password (also as
// keyboard-interactive, which servers with PAM ask for) when the server
// refused it. A target without either, or with a key that does not parse
// (with its passphrase), is a problem of its field.
func newEndpoint(s sftpkind.Settings, secrets map[string]creds.Secret) (endpoint, error) {
	e := endpoint{settings: s}
	if key := secrets[sftpkind.SecretPrivateKey]; !key.IsEmpty() {
		signer, err := sftpkind.ParseKey(key, secrets[sftpkind.SecretPassphrase])
		if err != nil {
			return endpoint{}, err
		}
		e.auth = append(e.auth, ssh.PublicKeys(signer))
	}
	if pass := secrets[sftpkind.SecretPassword]; !pass.IsEmpty() {
		e.auth = append(e.auth, ssh.Password(pass.Reveal()),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
				if len(questions) == 0 {
					return nil, nil
				}
				// Only the one hidden question a password is the answer to.
				if len(questions) != 1 || echos[0] {
					return nil, errors.New("the server asks more than a password")
				}
				return []string{pass.Reveal()}, nil
			}))
	}
	if len(e.auth) == 0 {
		return endpoint{}, rpc.Problemf(sftpkind.SecretPassword, sftpkind.ProblemCredentialRequired,
			"enter a password or a private key")
	}
	return e, nil
}

// session is one SSH connection with one SFTP channel. A canceled context
// aborts what it is doing by expiring the deadline of its TCP connection;
// it is then broken and must not go back to a pool.
type session struct {
	tcp    net.Conn
	client *ssh.Client
	sftp   *sftp.Client

	mu      sync.Mutex
	aborted bool
	usedAt  time.Time
}

// dial connects, checks the host key against the pin before anything else
// is sent and logs in. A server without the pinned key's algorithm is asked
// again for any key, without logging in, to tell which one it has now.
func dial(ctx context.Context, e endpoint) (*session, error) {
	pinned := e.settings.HostKey
	var trust error
	c, err := handshake(ctx, e, sftpkind.HostKeyAlgorithms(pinned), func(key ssh.PublicKey) error {
		trust = source.CheckPin(sftpkind.FieldHostKey, pinned, sftpkind.PinOf(key))
		return trust
	})
	var neg *ssh.AlgorithmNegotiationError
	switch {
	case trust != nil:
		return nil, trust
	case errors.As(err, &neg) && neg.What == "host key" && pinned != nil:
		return nil, presentedOther(ctx, e)
	case err != nil:
		return nil, err
	}
	return c, nil
}

// presentedOther reads the key of a server that has none of the pinned
// type and refuses it as another identity.
func presentedOther(ctx context.Context, e endpoint) error {
	var presented *source.Pin
	_, err := handshake(ctx, endpoint{settings: e.settings}, sftpkind.HostKeyAlgorithms(nil), func(key ssh.PublicKey) error {
		p := sftpkind.PinOf(key)
		presented = &p
		return errProbeDone
	})
	if presented == nil {
		return err
	}
	if err := source.CheckPin(sftpkind.FieldHostKey, e.settings.HostKey, *presented); err != nil {
		return err
	}
	return rpc.Errorf(rpc.KindProtocol, "the server offers no host key of the pinned type")
}

// handshake opens a session whose host key check is check, offering the
// host key algorithms.
func handshake(
	ctx context.Context, e endpoint, algorithms []string, check func(ssh.PublicKey) error,
) (*session, error) {
	addr := e.settings.Addr()
	d := net.Dialer{Timeout: handshakeTimeout}
	tcp, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", addr, err)
	}
	s := &session{tcp: tcp}
	stop := context.AfterFunc(ctx, s.abort)
	defer stop()
	s.deadline(time.Now().Add(handshakeTimeout))
	cfg := &ssh.ClientConfig{
		User:              e.settings.User,
		Auth:              e.auth,
		HostKeyAlgorithms: algorithms,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			return check(key)
		},
	}
	conn, chans, reqs, err := ssh.NewClientConn(tcp, addr, cfg)
	if err != nil {
		_ = tcp.Close()
		return nil, ctxErr(ctx, fmt.Errorf("connect to %s: %w", addr, err))
	}
	s.client = ssh.NewClient(conn, chans, reqs)
	s.sftp, err = sftp.NewClient(s.client, sftp.UseConcurrentWrites(true))
	if err != nil {
		_ = s.client.Close()
		return nil, ctxErr(ctx, fmt.Errorf("start SFTP on %s: %w", addr, err))
	}
	s.deadline(time.Time{})
	s.usedAt = time.Now()
	return s, nil
}

// run calls fn with the context watching the session.
func (s *session) run(ctx context.Context, fn func(c *sftp.Client) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, s.abort)
	defer stop()
	return ctxErr(ctx, fn(s.sftp))
}

// deadline sets the deadline of the TCP connection, unless an abort has
// expired it.
func (s *session) deadline(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aborted {
		_ = s.tcp.SetDeadline(t)
	}
}

func (s *session) abort() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.aborted = true
	_ = s.tcp.SetDeadline(time.Unix(1, 0))
}

func (s *session) broken() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.aborted
}

func (s *session) close() {
	if s.sftp != nil {
		_ = s.sftp.Close()
	}
	if s.client != nil {
		_ = s.client.Close()
	}
	_ = s.tcp.Close()
}

// ctxErr prefers the context's error: an aborted operation fails with a
// network error that says nothing about why.
func ctxErr(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	return err
}
