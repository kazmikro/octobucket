package ftpx

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"net/textproto"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const testTimeout = 15 * time.Second

// Runtime is the runtime of the ftp kind. It keeps a pool of sessions per
// connection (as set and with its password); Close ends them.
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

func target(t source.Target) (ftpkind.Settings, creds.Secret, error) {
	if t.Provider == nil || t.Provider.Kind() != ftpkind.KindID {
		return ftpkind.Settings{}, creds.Secret{}, rpc.Errorf(rpc.KindNotImplemented,
			"not an FTP connection")
	}
	s, err := ftpkind.DecodeSettings(t.Settings)
	if err != nil {
		return ftpkind.Settings{}, creds.Secret{}, err
	}
	// Saved settings hold the clean root; one saved with ".." before that
	// was refused must not be browsed or synced by where its names lead.
	if s.Root, err = source.CleanRoot("root", s.Root); err != nil {
		return ftpkind.Settings{}, creds.Secret{}, err
	}
	return s, t.Secrets[ftpkind.SecretPassword], nil
}

// pool returns the pool of the target, made on first use; a changed
// setting or password makes another pool.
func (r *Runtime) pool(t source.Target) (*pool, error) {
	s, pass, err := target(t)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write(t.Settings)
	h.Write([]byte{0})
	h.Write([]byte(pass.Reveal()))
	key := t.ConnID + "/" + hex.EncodeToString(h.Sum(nil))
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errPoolClosed
	}
	if p, ok := r.pools[key]; ok {
		return p, nil
	}
	ep, err := newEndpoint(s, pass)
	if err != nil {
		return nil, rpc.Problemf("caCert", source.ProblemCACertInvalid, "%v", err)
	}
	p := newPool(ep)
	r.pools[key] = p
	return p, nil
}

// Test logs in on a session of its own and checks the folder.
func (r *Runtime) Test(ctx context.Context, t source.Target) (source.TestResult, error) {
	s, pass, err := target(t)
	if err != nil {
		return source.TestResult{}, err
	}
	ep, err := newEndpoint(s, pass)
	if err != nil {
		return source.TestResult{}, rpc.Problemf("caCert", source.ProblemCACertInvalid, "%v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	start := time.Now()
	c, err := dial(ctx, ep, nil)
	if err != nil {
		return source.TestResult{}, testError(err)
	}
	defer c.close()
	err = c.run(ctx, func(sc *ftp.ServerConn) error {
		if s.Root == "" {
			return nil
		}
		return sc.ChangeDir(s.Root)
	})
	if err != nil {
		e := rpc.Errorf(rpc.KindNotFound, "folder %s cannot be opened: %v", s.Root, err)
		e.Data.Detail = source.ProblemRootNotFound
		return source.TestResult{}, e
	}
	features, ok := r.providers.Matrix(t.Provider.ID())
	if !ok {
		return source.TestResult{}, rpc.InvalidParamsf("unknown provider %q", t.Provider.ID())
	}
	res := source.TestResult{Latency: time.Since(start), Warnings: []string{}, Features: features}
	if s.TLS != ftpkind.TLSNone && s.InsecureTLS {
		res.Warnings = append(res.Warnings, "insecureTls")
	}
	return res, nil
}

// testError classifies why a session could not be opened.
func testError(err error) error {
	var (
		te      *textproto.Error
		verErr  *tls.CertificateVerificationError
		certErr x509.UnknownAuthorityError
		hostErr x509.HostnameError
		invErr  x509.CertificateInvalidError
		recErr  tls.RecordHeaderError
		netErr  net.Error
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return rpc.Errorf(rpc.KindNetwork, "the server did not answer in time: %v", err)
	case errors.As(err, &verErr), errors.As(err, &certErr), errors.As(err, &hostErr),
		errors.As(err, &invErr), errors.As(err, &recErr):
		return rpc.Errorf(rpc.KindTLS, "%v", err)
	case errors.As(err, &te) && (te.Code == ftp.StatusNotLoggedIn || te.Code == 430):
		return rpc.Errorf(rpc.KindAuth, "the server refused the user or password: %v", err)
	case errors.As(err, &te):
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
	feat, base, err := p.probe(ctx)
	if err != nil {
		return nil, testError(err)
	}
	return &files{pool: p, feat: feat, base: base}, nil
}

// ResolveRoot is the folder the paths of the target start in, as its pool
// learned it at its first login.
func (r *Runtime) ResolveRoot(ctx context.Context, t source.Target) (string, error) {
	p, err := r.pool(t)
	if err != nil {
		return "", err
	}
	_, base, err := p.probe(ctx)
	if err != nil {
		return "", testError(err)
	}
	return strings.Trim(base, "/"), nil
}

// Remote is rclone's ftp backend at a folder of the target (loc.Prefix), with
// the options the server's features need.
func (r *Runtime) Remote(ctx context.Context, t source.Target, loc source.Location) (source.Remote, error) {
	s, pass, err := target(t)
	if err != nil {
		return source.Remote{}, err
	}
	if !loc.CustomerKey.IsEmpty() {
		return source.Remote{}, rpc.InvalidParamsf("FTP has no encryption keys")
	}
	prefix, err := source.CleanPath(loc.Prefix)
	if err != nil {
		return source.Remote{}, rpc.InvalidParamsf("path %q is outside the connection", loc.Prefix)
	}
	p, err := r.pool(t)
	if err != nil {
		return source.Remote{}, err
	}
	feat, base, err := p.probe(ctx)
	if err != nil {
		return source.Remote{}, testError(err)
	}
	obscured, err := rclone.Obscure(pass.Reveal())
	if err != nil {
		return source.Remote{}, err
	}
	cfg := map[string]string{
		"TYPE": "ftp",
		"HOST": s.Host,
		"PORT": strconv.Itoa(s.Port),
		"USER": s.User,
		"PASS": obscured,
	}
	switch s.TLS {
	case ftpkind.TLSExplicit:
		cfg["EXPLICIT_TLS"] = "true"
	case ftpkind.TLSImplicit:
		cfg["TLS"] = "true"
	}
	if s.TLS != ftpkind.TLSNone && s.InsecureTLS {
		cfg["NO_CHECK_CERTIFICATE"] = "true"
	}
	if !feat.mlsd {
		cfg["FORCE_LIST_HIDDEN"] = "true"
	}
	if !feat.mfmt && feat.mdtm {
		cfg["WRITING_MDTM"] = "true"
	}
	rm := source.Remote{
		Config:  cfg,
		Path:    path.Join(base, prefix),
		Secrets: []creds.Secret{pass, creds.NewSecret(obscured)},
	}
	if s.TLS != ftpkind.TLSNone && s.CACert != "" {
		rm.CACerts = []string{s.CACert}
	}
	return rm, nil
}
