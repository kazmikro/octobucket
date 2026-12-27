// Package testdir is a kind of storage that is not S3: a folder on this
// computer. It is registered only with -debug-api, to show that clients hide
// what belongs to S3 by the profile and the descriptor alone. Its providers
// differ in what their matrix offers: testdir nothing, testpaths what FTP
// does, without a server; testtrust pins an identity and testsignin signs
// in to a fake authorization server.
package testdir

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/oauth"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const (
	KindID  source.KindID = "testdir"
	ID                    = "testdir"
	PathsID               = "testpaths"
)

// SecretToken is optional and unused: it takes the kind through the keyring.
// SecretKey (testpaths only) is an optional PEM text, typed in or taken from
// a file, that only has to parse: a multi-line secret.
const (
	SecretToken = "token"
	SecretKey   = "key"
)

type Settings struct {
	Root string `json:"root"`
	// HostKey is the pinned identity of the folder (testtrust only).
	HostKey *source.Pin `json:"hostKey,omitempty"`
	// Account and AccountID are who signed in (testsignin only).
	Account   string `json:"account,omitempty"`
	AccountID string `json:"accountId,omitempty"`
}

// Problems of the settings (field errors) and of a connection test (error
// details).
const (
	ProblemRootRequired    = "rootRequired"
	ProblemRootNotAbsolute = "rootNotAbsolute"
	ProblemKeyNotPEM       = "testKeyNotPem"
)

func Problems() []string {
	return []string{
		ProblemRootRequired, ProblemRootNotAbsolute, ProblemKeyNotPEM,
	}
}

func decode(raw json.RawMessage) (Settings, error) {
	var s Settings
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return s, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Settings{}, rpc.InvalidParamsf("settings: %v", err)
	}
	return s, nil
}

type Kind struct{}

var (
	_ source.Kind            = Kind{}
	_ source.SecretsChecker  = Kind{}
	_ source.TypedPrefixKind = Kind{}
)

func (Kind) ID() source.KindID { return KindID }

func (Kind) SecretNames() []string { return []string{SecretToken, SecretKey} }

// Problems are the codes the kind sends, for the test that every code has a
// text in the clients.
func (Kind) Problems() []string { return Problems() }

func (Kind) Describe(p source.Provider) source.Form {
	fields := []source.Field{
		{ID: "root", Type: source.FieldPath, Required: true,
			Label:       source.Text{Key: "field.testdir.root", Text: "Folder"},
			Placeholder: "/home/user/data"},
	}
	if variant(p).signIn {
		return source.Form{Fields: append(fields, accountField())}
	}
	fields = append(fields, source.Field{ID: SecretToken, Type: source.FieldPassword, Secret: true,
		Label: source.Text{Key: "field.testdir.token", Text: "Token (optional)"}})
	if variant(p).key {
		fields = append(fields, source.Field{ID: SecretKey, Type: source.FieldPEM, Secret: true,
			Label:       source.Text{Key: "field.testpaths.key", Text: "Key (optional)"},
			Placeholder: "-----BEGIN PRIVATE KEY-----",
			FromFile:    &source.Text{Key: "field.testpaths.key.fromFile", Text: "From file…"},
			Clear:       &source.Text{Key: "field.testpaths.key.clear", Text: "Remove the stored key"}})
	}
	if variant(p).trust {
		fields = append(fields, hostKeyField())
	}
	return source.Form{Fields: fields}
}

func (Kind) Normalize(p source.Provider, d *source.Draft, mode source.SecretMode) error {
	if _, sent := d.Secrets[SecretKey]; sent && !variant(p).key {
		return rpc.InvalidParamsf("unknown secret %q", SecretKey)
	}
	s, err := decode(d.Settings)
	if err != nil {
		return err
	}
	if s.HostKey != nil && !variant(p).trust {
		return rpc.InvalidParamsf("settings: unknown field %q", FieldHostKey)
	}
	if (s.Account != "" || s.AccountID != "") && !variant(p).signIn {
		return rpc.InvalidParamsf("settings: unknown field %q", FieldAccount)
	}
	var problems []error
	if token, sent := d.Secrets[SecretToken]; variant(p).signIn && mode == source.SecretRequired &&
		(!sent || token == nil || *token == "") {
		problems = append(problems, rpc.Problemf(FieldAccount, source.ProblemSignInRequired, "sign in first"))
	}
	s.Root = strings.TrimSpace(s.Root)
	switch {
	case s.Root == "":
		problems = append(problems, rpc.Problemf("root", ProblemRootRequired, "folder is required"))
	case !filepath.IsAbs(s.Root):
		problems = append(problems, rpc.Problemf("root", ProblemRootNotAbsolute, "folder must be an absolute path"))
	default:
		s.Root = filepath.Clean(s.Root)
	}
	if s.HostKey, err = normalizePin(s.HostKey); err != nil {
		problems = append(problems, err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	d.Settings = raw
	return errors.Join(problems...)
}

// CheckSecrets: a key sent has to be PEM.
func (Kind) CheckSecrets(_ source.Provider, _ json.RawMessage, sent map[string]creds.Secret) error {
	key, ok := sent[SecretKey]
	if !ok {
		return nil
	}
	if block, _ := pem.Decode([]byte(key.Reveal())); block == nil {
		return rpc.Problemf(SecretKey, ProblemKeyNotPEM, "the key is not PEM text")
	}
	return nil
}

func (Kind) Summary(_ source.Provider, settings json.RawMessage) string {
	s, _ := decode(settings)
	return s.Root
}

// StorageKey: every folder is in the one file system of this computer; for
// testsignin it is also the account's, as the storage of a service would be.
func (Kind) StorageKey(p source.Provider, settings json.RawMessage) string {
	if !variant(p).signIn {
		return "testdir:"
	}
	s, _ := decode(settings)
	return "testdir:" + s.AccountID
}

func (Kind) StorageRoot(_ source.Provider, settings json.RawMessage) string {
	s, _ := decode(settings)
	if s.Root == "" {
		return ""
	}
	// Clean, as Files and Remote join their paths to the root.
	return strings.Trim(filepath.ToSlash(filepath.Clean(s.Root)), "/")
}

func (Kind) NormalizePrefix(prefix string) (string, error) { return source.CleanPath(prefix) }

func (Kind) TypedPrefix(text string) string { return source.TypedPath(text) }

type provider struct {
	id   string
	info source.Info
	// paths: browsed, transferred to and synced, as FTP is.
	paths bool
	// key: the connections have the secret SecretKey.
	key bool
	// trust: the identity of the folder is pinned (FieldHostKey).
	trust bool
	// signIn: the connections sign in to a fake service (FieldAccount).
	signIn bool
}

// variant is what sets the provider of a connection apart; the zero value
// for one of another package.
func variant(p source.Provider) provider {
	v, _ := p.(provider)
	return v
}

// New returns the provider whose matrix offers nothing.
func New() source.Provider {
	return provider{id: ID, info: source.Info{
		Name:  source.Text{Key: "provider.testdir.name", Text: "Test folder"},
		Hint:  source.Text{Key: "provider.testdir.hint", Text: "A local folder (debug only)"},
		Badge: "TD",
	}}
}

// NewPaths returns the provider with the browser, transfers and sync: the
// route of a kind with paths, checked without a server.
func NewPaths() source.Provider {
	return provider{id: PathsID, paths: true, key: true, info: source.Info{
		Name: source.Text{Key: "provider.testpaths.name", Text: "Test folder with paths"},
		Hint: source.Text{Key: "provider.testpaths.hint",
			Text: "A local folder to browse, transfer and sync (debug only)"},
		Badge: "TP",
	}}
}

func (p provider) ID() string { return p.id }

func (provider) Kind() source.KindID { return KindID }

func (p provider) Info() source.Info { return p.info }

func (p provider) Matrix() []source.Feature {
	if p.paths {
		return pathsMatrix()
	}
	return emptyMatrix()
}

// pathsMatrix is that of FTP: files and folders, copies through this
// computer (the Files have no server-side copy).
func pathsMatrix() []source.Feature {
	return []source.Feature{
		{ID: source.FeatureBrowse, Status: source.StatusSupported},
		{ID: source.FeatureTransfers, Status: source.StatusSupported},
		{ID: source.FeatureSync, Status: source.StatusSupported},
		{ID: source.FeatureServerCopy, Status: source.StatusPartial, Reason: source.ReasonCopyThroughClient},
		{ID: source.FeatureMove, Status: source.StatusSupported},
		{ID: source.FeatureReplaceFiles, Status: source.StatusSupported},
		{ID: source.FeatureDeleteFolders, Status: source.StatusSupported},
	}
}

// emptyMatrix offers no feature yet; what is not about buckets and objects
// never will be.
func emptyMatrix() []source.Feature {
	m := make([]source.Feature, 0, len(source.Features()))
	for _, id := range source.Features() {
		reason := source.ReasonNotApplicable
		switch id {
		case source.FeatureBuckets, source.FeatureBrowse, source.FeatureTransfers,
			source.FeatureSync:
			reason = source.ReasonNotInThisVersion
		}
		m = append(m, source.Feature{ID: id, Status: source.StatusUnsupported, Reason: reason})
	}
	return m
}

// Runtime serves every provider of the kind. Its zero value serves all but
// testsignin, which needs NewRuntime.
type Runtime struct {
	providers *source.Registry
	fake      *fakeIdP
	// tokens keeps the tokens of testsignin fresh; nil: they are used as
	// they are stored.
	tokens *oauth.Tokens
	// throttle limits the calls of the files of the providers with paths.
	throttle *throttle
}

var (
	_ source.Runtime = Runtime{}
	_ io.Closer      = Runtime{}
)

// Option sets a knob of the fakes of the runtime (tests).
type Option interface {
	apply(*options)
}

type options struct {
	conns         source.Connections
	secrets       source.SecretWriter
	tokenLifetime time.Duration
	tokenDelay    time.Duration
	throttle      int
}

type throttleOption int

func (n throttleOption) apply(o *options) { o.throttle = int(n) }

// WithThrottle makes every n-th call of the files of the providers with
// paths answer as a rate limit does: wait 2 seconds (0: never).
func WithThrottle(n int) Option { return throttleOption(n) }

type connectionsOption struct {
	conns   source.Connections
	secrets source.SecretWriter
}

func (c connectionsOption) apply(o *options) { o.conns, o.secrets = c.conns, c.secrets }

// WithConnections lets the runtime refresh the tokens of saved testsignin
// connections and store them (source.Env).
func WithConnections(conns source.Connections, secrets source.SecretWriter) Option {
	return connectionsOption{conns: conns, secrets: secrets}
}

type tokenLifetimeOption time.Duration

func (d tokenLifetimeOption) apply(o *options) { o.tokenLifetime = time.Duration(d) }

// WithTokenLifetime sets how long the access tokens of the fake
// authorization server live (default an hour).
func WithTokenLifetime(d time.Duration) Option { return tokenLifetimeOption(d) }

type tokenDelayOption time.Duration

func (d tokenDelayOption) apply(o *options) { o.tokenDelay = time.Duration(d) }

// WithTokenDelay holds every refresh at the fake authorization server back.
func WithTokenDelay(d time.Duration) Option { return tokenDelayOption(d) }

// NewRuntime takes the profiles of tests from reg.
func NewRuntime(reg *source.Registry, opts ...Option) Runtime {
	var o options
	for _, opt := range opts {
		opt.apply(&o)
	}
	fake := newFakeIdP(o.tokenLifetime, o.tokenDelay)
	r := Runtime{providers: reg, fake: fake}
	if o.throttle > 0 {
		r.throttle = &throttle{every: int64(o.throttle)}
	}
	if o.conns != nil {
		// A token is renewed a quarter of its life before it expires, at
		// most a minute: the fake's may live for seconds.
		r.tokens = oauth.NewTokens(o.conns, o.secrets, oauth.WithMargin(min(time.Minute, fake.lifetime/4)))
	}
	return r
}

// Close stops the fake authorization server.
func (r Runtime) Close() error {
	if r.fake == nil {
		return nil
	}
	return r.fake.close()
}

// Test checks that the root is a folder; it has no buckets to count.
func (r Runtime) Test(ctx context.Context, t source.Target) (source.TestResult, error) {
	s, err := decode(t.Settings)
	if err != nil {
		return source.TestResult{}, err
	}
	start := time.Now()
	fi, err := os.Stat(s.Root)
	switch {
	case errors.Is(err, os.ErrNotExist):
		e := rpc.Errorf(rpc.KindNotFound, "folder %s does not exist", s.Root)
		e.Data.Detail = source.ProblemRootNotFound
		return source.TestResult{}, e
	case err != nil:
		return source.TestResult{}, rpc.Errorf(rpc.KindAccessDenied, "%v", err)
	case !fi.IsDir():
		e := rpc.Errorf(rpc.KindValidation, "%s is not a folder", s.Root)
		e.Data.Detail = source.ProblemRootNotDir
		return source.TestResult{}, e
	}
	if variant(t.Provider).trust {
		if err := checkIdentity(s); err != nil {
			return source.TestResult{}, err
		}
	}
	if variant(t.Provider).signIn {
		if err := r.signedIn(ctx, t); err != nil {
			return source.TestResult{}, err
		}
	}
	features, ok := r.providers.Matrix(t.Provider.ID())
	if !ok {
		return source.TestResult{}, rpc.InvalidParamsf("unknown provider %q", t.Provider.ID())
	}
	return source.TestResult{Latency: time.Since(start), Warnings: []string{}, Features: features},
		nil
}

// Remote is rclone's local backend at a path under the root (loc.Prefix).
// For testtrust it carries the pin as the file a real kind gives rclone to
// check the server with, for testsignin the token as rclone's option
// (rclone's local backend has no such options and ignores them).
func (r Runtime) Remote(ctx context.Context, t source.Target, loc source.Location) (source.Remote, error) {
	s, err := decode(t.Settings)
	if err != nil {
		return source.Remote{}, err
	}
	config := map[string]string{"TYPE": "local"}
	var secrets []creds.Secret
	if variant(t.Provider).signIn {
		tok, err := r.access(ctx, t)
		if err != nil {
			return source.Remote{}, err
		}
		secret := oauth.TokenSecret(tok)
		config["TOKEN"] = secret.Reveal()
		secrets = []creds.Secret{secret, tok.AccessToken, tok.RefreshToken}
	}
	var files []source.RemoteFile
	if variant(t.Provider).trust {
		if err := checkIdentity(s); err != nil {
			return source.Remote{}, err
		}
		files = []source.RemoteFile{{Option: "KNOWN_HOSTS_FILE", Content: s.HostKey.Value + "\n"}}
	}
	if !loc.CustomerKey.IsEmpty() {
		return source.Remote{}, rpc.InvalidParamsf("folders have no encryption keys")
	}
	path := filepath.Join(s.Root, filepath.FromSlash(loc.Prefix))
	rel, err := filepath.Rel(s.Root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return source.Remote{}, rpc.InvalidParamsf("path %q is outside the folder", loc.Prefix)
	}
	return source.Remote{
		Config:  config,
		Path:    path,
		Secrets: secrets,
		Files:   files,
	}, nil
}
