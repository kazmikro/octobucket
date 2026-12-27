package sftpx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/source"
)

const testTimeout = 20 * time.Second

// Runtime is the runtime of the sftp kind. It keeps a pool of sessions per
// connection (as set and with its secrets); Close ends them.
type Runtime struct {
	providers *source.Registry

	mu     sync.Mutex
	pools  map[string]*pool
	closed bool
}

var (
	_ source.Runtime      = (*Runtime)(nil)
	_ source.FilesRuntime = (*Runtime)(nil)
	_ source.Forgetter    = (*Runtime)(nil)
	_ source.RootResolver = (*Runtime)(nil)
)

// NewRuntime takes the profiles of tests from reg.
func NewRuntime(reg *source.Registry) *Runtime {
	return &Runtime{providers: reg, pools: make(map[string]*pool)}
}

// Close ends the idle sessions of every pool.
func (r *Runtime) Close() error {
	r.mu.Lock()
	pools := r.pools
	r.pools, r.closed = make(map[string]*pool), true
	r.mu.Unlock()
	for _, p := range pools {
		p.close()
	}
	return nil
}

// Forget retires the pools of a connection that changed or is gone: their
// idle sessions end now, the sessions in use when they are put back. Files
// opened before keep working; the next Files makes a new pool.
func (r *Runtime) Forget(connID string) {
	if connID == "" {
		return
	}
	r.mu.Lock()
	var retired []*pool
	for key, p := range r.pools {
		if strings.HasPrefix(key, connID+"/") {
			retired = append(retired, p)
			delete(r.pools, key)
		}
	}
	r.mu.Unlock()
	for _, p := range retired {
		p.retire()
	}
}

func settingsOf(t source.Target) (sftpkind.Settings, error) {
	if t.Provider == nil || t.Provider.Kind() != sftpkind.KindID {
		return sftpkind.Settings{}, rpc.Errorf(rpc.KindNotImplemented, "not an SFTP connection")
	}
	s, err := sftpkind.DecodeSettings(t.Settings)
	if err != nil {
		return sftpkind.Settings{}, err
	}
	// Saved settings hold the clean root; one saved with ".." before that
	// was refused must not be browsed or synced by where its names lead.
	if s.Root, err = source.CleanRoot("root", s.Root); err != nil {
		return sftpkind.Settings{}, err
	}
	return s, nil
}

// pool returns the pool of the target, made on first use; a changed
// setting or secret makes another pool.
func (r *Runtime) pool(t source.Target) (*pool, error) {
	s, err := settingsOf(t)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write(t.Settings)
	for _, name := range (sftpkind.Kind{}).SecretNames() {
		h.Write([]byte{0})
		h.Write([]byte(t.Secrets[name].Reveal()))
	}
	key := t.ConnID + "/" + hex.EncodeToString(h.Sum(nil))
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errPoolClosed
	}
	if p, ok := r.pools[key]; ok {
		return p, nil
	}
	ep, err := newEndpoint(s, t.Secrets)
	if err != nil {
		return nil, err
	}
	p := newPool(ep)
	r.pools[key] = p
	return p, nil
}

// Test logs in on a session of its own and checks the folder.
func (r *Runtime) Test(ctx context.Context, t source.Target) (source.TestResult, error) {
	s, err := settingsOf(t)
	if err != nil {
		return source.TestResult{}, err
	}
	ep, err := newEndpoint(s, t.Secrets)
	if err != nil {
		return source.TestResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	start := time.Now()
	sess, err := dial(ctx, ep)
	if err != nil {
		return source.TestResult{}, dialError(err)
	}
	defer sess.close()
	if s.Root != "" {
		if err := checkRoot(ctx, sess, s.Root); err != nil {
			return source.TestResult{}, err
		}
	}
	features, ok := r.providers.Matrix(t.Provider.ID())
	if !ok {
		return source.TestResult{}, rpc.InvalidParamsf("unknown provider %q", t.Provider.ID())
	}
	return source.TestResult{Latency: time.Since(start), Warnings: []string{}, Features: features}, nil
}

func checkRoot(ctx context.Context, sess *session, root string) error {
	var e source.Entry
	err := sess.run(ctx, func(c *sftp.Client) error {
		var err error
		e, err = stat(c, "", root)
		return err
	})
	switch {
	case errors.Is(err, source.ErrNotFound), errors.Is(err, source.ErrPermission):
		re := rpc.Errorf(rpc.KindNotFound, "folder %s cannot be opened: %v", root, err)
		re.Data.Detail = source.ProblemRootNotFound
		return re
	case err != nil:
		return dialError(err)
	case !e.IsDir:
		re := rpc.Errorf(rpc.KindValidation, "%s is not a folder", root)
		re.Data.Detail = source.ProblemRootNotDir
		return re
	}
	return nil
}

// dialError classifies why a session could not be opened; the errors of
// the kind (an untrusted server, a problem of the settings) stay as they
// are.
func dialError(err error) error {
	var (
		re     *rpc.Error
		neg    *ssh.AlgorithmNegotiationError
		netErr net.Error
	)
	switch {
	case errors.As(err, &re), errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return rpc.Errorf(rpc.KindNetwork, "the server did not answer in time: %v", err)
	// The library has no error type for a refused login.
	case strings.Contains(err.Error(), "ssh: unable to authenticate"):
		return rpc.Errorf(rpc.KindAuth, "the server refused the user, password or key: %v", err)
	case errors.As(err, &neg):
		return rpc.Errorf(rpc.KindProtocol, "%v", err)
	case errors.As(err, &netErr):
		return rpc.Errorf(rpc.KindNetwork, "%v", err)
	}
	return rpc.Errorf(rpc.KindNetwork, "%v", err)
}

// Files opens the files of the target on its pool.
func (r *Runtime) Files(ctx context.Context, t source.Target) (source.Files, error) {
	p, err := r.pool(t)
	if err != nil {
		return nil, err
	}
	base, err := p.probe(ctx)
	if err != nil {
		return nil, dialError(err)
	}
	f := &files{pool: p, base: base}
	f.base, err = f.resolvedDir(ctx, base)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// ResolveRoot is the folder the paths of the target start in, as its pool
// learned it at its first login.
func (r *Runtime) ResolveRoot(ctx context.Context, t source.Target) (string, error) {
	p, err := r.pool(t)
	if err != nil {
		return "", err
	}
	base, err := p.probe(ctx)
	if err != nil {
		return "", dialError(err)
	}
	return strings.Trim(base, "/"), nil
}

// Remote is rclone's sftp backend at a folder of the target (loc.Prefix).
// The host key is checked first, on a session of the pool, and pinned for
// rclone too: known hosts with only it, and only the algorithms of its
// type. The key goes to rclone as a file, its passphrase and the password
// obscured. The server runs no commands for rclone (shell_type none):
// servers offering SFTP only refuse them, and rclone would otherwise try
// to find a shell and checksum commands on every run.
func (r *Runtime) Remote(ctx context.Context, t source.Target, loc source.Location) (source.Remote, error) {
	s, err := settingsOf(t)
	if err != nil {
		return source.Remote{}, err
	}
	if !loc.CustomerKey.IsEmpty() {
		return source.Remote{}, rpc.InvalidParamsf("SFTP has no encryption keys")
	}
	prefix, err := source.CleanPath(loc.Prefix)
	if err != nil {
		return source.Remote{}, rpc.InvalidParamsf("path %q is outside the connection", loc.Prefix)
	}
	p, err := r.pool(t)
	if err != nil {
		return source.Remote{}, err
	}
	base, err := p.probe(ctx)
	if err != nil {
		return source.Remote{}, dialError(err)
	}
	f := files{pool: p, base: base}
	resolved, err := f.resolvedDir(ctx, path.Join(base, prefix))
	if err != nil {
		return source.Remote{}, err
	}
	hosts, err := knownHostsLine(s)
	if err != nil {
		return source.Remote{}, err
	}
	cfg := map[string]string{
		"TYPE":                "sftp",
		"HOST":                s.Host,
		"PORT":                strconv.Itoa(s.Port),
		"USER":                s.User,
		"SHELL_TYPE":          "none",
		"HOST_KEY_ALGORITHMS": strings.Join(sftpkind.HostKeyAlgorithms(s.HostKey), " "),
	}
	rm := source.Remote{
		Config: cfg,
		Path:   resolved, CanonicalPath: true,
		Files: []source.RemoteFile{{Option: "KNOWN_HOSTS_FILE", Content: hosts}},
	}
	obscure := func(option string, v creds.Secret) error {
		if v.IsEmpty() {
			return nil
		}
		o, err := rclone.Obscure(v.Reveal())
		if err != nil {
			return err
		}
		cfg[option] = o
		rm.Secrets = append(rm.Secrets, v, creds.NewSecret(o))
		return nil
	}
	if err := obscure("PASS", t.Secrets[sftpkind.SecretPassword]); err != nil {
		return source.Remote{}, err
	}
	if key := t.Secrets[sftpkind.SecretPrivateKey]; !key.IsEmpty() {
		rm.Files = append(rm.Files, source.RemoteFile{Option: "KEY_FILE", Content: key.Reveal(), Secret: true})
		if err := obscure("KEY_FILE_PASS", t.Secrets[sftpkind.SecretPassphrase]); err != nil {
			return source.Remote{}, err
		}
	}
	return rm, nil
}

// knownHostsLine is the pinned host key as a line of known_hosts for the
// address of the server, as ssh writes and matches it: the host for port
// 22, [host]:port for any other.
func knownHostsLine(s sftpkind.Settings) (string, error) {
	if s.HostKey == nil {
		return "", rpc.Errorf(rpc.KindInternal, "the connection has no pinned host key")
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(s.HostKey.Value))
	if err != nil {
		return "", rpc.Problemf(sftpkind.FieldHostKey, source.ProblemPinInvalid,
			"the host key cannot be read: %v", err)
	}
	return knownhosts.Line([]string{knownhosts.Normalize(s.Addr())}, key) + "\n", nil
}
