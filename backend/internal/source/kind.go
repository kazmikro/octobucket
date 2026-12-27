package source

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"octobucket/backend/internal/creds"
)

// Kind is a kind of storage: how the settings of its connections look, which
// secrets they have and what they are checked against. A kind knows its
// providers only through their interfaces.
type Kind interface {
	ID() KindID
	// SecretNames are the names of the secrets a connection of the kind can
	// have, in the order clients show them.
	SecretNames() []string
	// Describe is the schema of the connection form of a provider.
	Describe(p Provider) Form
	// Normalize fills in what follows from the provider and the settings of
	// d (defaults, derived values) and replaces d.Settings with the result.
	// It may also drop entries of d.Secrets that mean keeping the stored
	// secret, such as an empty value the kind does not take as removal.
	// It reports every problem it finds as a coded field error
	// (rpc.Problemf), joined; d.Settings is filled in as far as it could be.
	// Malformed settings are an invalidParams error.
	Normalize(p Provider, d *Draft, mode SecretMode) error
	// Summary is a short text that tells connections apart in a list, made
	// of values (a host name, a path), never of words to translate.
	Summary(p Provider, settings json.RawMessage) string
	// StorageKey names the storage the settings address: two connections
	// with the same key reach the same data, each from its StorageRoot
	// (or, for a LoginRootKind, from the root the server resolves).
	StorageKey(p Provider, settings json.RawMessage) string
	// StorageRoot is where the paths of a connection start in its storage:
	// "/"-separated, without a leading or trailing "/", "" for the top,
	// and the same for every spelling of a folder ("." and ".." elements,
	// doubled "/"): jobs compare folders by it, and it must be the folder
	// Files and Remote start in (sourcetest.RunRoots).
	StorageRoot(p Provider, settings json.RawMessage) string
	// NormalizePrefix makes the prefix of a location (a job side) the one
	// the kind's Remote addresses, without a trailing "/" ("" for the
	// root). The prefix is an address already (a listing or a saved job
	// gave it) and keeps naming the same place: what a person typed goes
	// through TypedPrefix first. It returns ErrPathOutside for a path that
	// leaves the root and ErrPrefixUnsupported for one the kind cannot
	// address as it is.
	NormalizePrefix(prefix string) (string, error)
}

// TypedPrefixKind is a Kind where a person types a prefix otherwise than
// the kind addresses it (a path: "\" between folders, which in an address
// is a character of a name).
type TypedPrefixKind interface {
	// TypedPrefix is the prefix the typed text means, for NormalizePrefix
	// to judge. The name of a new folder is judged so too: it must come
	// back unchanged.
	TypedPrefix(text string) string
}

// ParamsKind is a Kind whose providers add params to the features of their
// matrix (limits, ARNs): fs is the matrix or a profile merged from it, and
// the result keeps its order.
type ParamsKind interface {
	WithParams(p Provider, fs []Feature) []Feature
}

// LoginRootKind is a Kind whose connections can start in the folder the
// server logs their user into (a home folder, a chroot), which only the
// server knows: StorageRoot is "" for them. Its Runtime is a RootResolver.
type LoginRootKind interface {
	// LoginRoot names the login folder of settings that start in it, ""
	// for settings with a root of their own: two connections with the same
	// StorageKey and LoginRoot start in the same folder.
	LoginRoot(p Provider, settings json.RawMessage) string
}

// SettingsUpgrader is a Kind whose saved settings had an earlier shape.
// Connections are upgraded when they are loaded, and saved in the current
// shape: changed is false for settings already in it.
type SettingsUpgrader interface {
	UpgradeSettings(p Provider, saved json.RawMessage) (upgraded json.RawMessage, changed bool, err error)
}

// SecretsChecker is a Kind that checks the values of secrets (a key that
// must parse), not only that they are there: provider.resolve gets no values
// (Normalize sees placeholders there), so the core calls CheckSecrets after
// Normalize on create, update and test only, with the values the draft sends
// (not the stored ones it keeps). Problems are coded field errors, joined.
type SecretsChecker interface {
	CheckSecrets(p Provider, settings json.RawMessage, sent map[string]creds.Secret) error
}

// ErrPrefixUnsupported is a prefix the kind cannot address unchanged.
var ErrPrefixUnsupported = errors.New("the prefix cannot be addressed as it is")

// Draft is a connection as a client sends it to create, update, test or
// resolve one.
type Draft struct {
	Name     string          `json:"name"`
	Provider string          `json:"provider"`
	Settings json.RawMessage `json:"settings,omitempty"`
	// Secrets by name: a missing (or null) entry keeps the stored secret; ""
	// removes it where the kind allows.
	Secrets map[string]*string `json:"secrets,omitempty"`
	// Files take secrets from files: secret name -> absolute local path. The
	// core reads the file before the kind sees the draft, as if its content
	// were sent in Secrets (a secret is sent or taken from a file, not both),
	// only for a secret field with FromFile.
	Files map[string]string `json:"files,omitempty"`
	// SignIn refers to a finished sign-in (signin.start): the core puts its
	// secrets and settings into the draft before the kind sees it.
	SignIn string `json:"signIn,omitempty"`
	// Acknowledged are the codes of warnings (WarningsKind) the user has
	// accepted for these settings: one that needs it is refused without.
	Acknowledged []string `json:"acknowledged,omitempty"`
}

// SecretMode says whether Normalize requires the secrets a connection
// cannot work without.
type SecretMode int

const (
	// SecretRequired is for creating a connection or testing a new one.
	SecretRequired SecretMode = iota + 1
	// SecretOptional is for updating: a secret not sent keeps the stored one.
	SecretOptional
)

// Target is a connection, saved or not, with its secrets: what a Runtime
// works on.
type Target struct {
	// ConnID is the saved connection, "" for a draft.
	ConnID string
	// Name is what the user calls the connection, for messages.
	Name     string
	Provider Provider
	Settings json.RawMessage
	Secrets  map[string]creds.Secret
}

// TestResult is what a connection test found.
type TestResult struct {
	Latency time.Duration
	// BucketCount is nil for kinds without buckets.
	BucketCount *int
	// Warnings are codes: "insecureTls"; the core adds those of the kind
	// (WarningsKind).
	Warnings []string
	// Features is the provider's profile as checked against the server.
	Features []Feature
}

// Location is a place in a connection's storage: a bucket and a prefix, or
// only a path (Prefix) for kinds without buckets.
type Location struct {
	Bucket string
	Prefix string
	// CustomerKey is an SSE-C key in base64 that rclone reads and writes the
	// location with; empty for none. Kinds without customer keys refuse it.
	CustomerKey creds.Secret
}

// Remote is an rclone remote for a location: its backend options, set
// through RCLONE_CONFIG_<NAME>_<OPTION> environment variables, and the path
// in it.
type Remote struct {
	// Config holds rclone's options by their upper-case names (TYPE, ...).
	// Everything about TLS verification belongs here (a backend option, or
	// a global one set for this remote only as OVERRIDE.<NAME>): the flags
	// of a run apply to both sides of a job.
	Config map[string]string
	Path   string
	// CanonicalPath means Path is an absolute directory resolved by the server.
	// Jobs compare it across remotes sharing storage and bind it to a dry run.
	CanonicalPath bool
	// Secrets are values of Config that must not reach logs or the UI.
	Secrets []creds.Secret
	// CACerts are PEM certificates to trust in addition to the system's.
	CACerts []string
	// Files are options whose value is a file (a key, known hosts): the
	// core writes each to a temporary file only the user can read, for the
	// run only, and sets the option to its path. An option is in Config or
	// in Files, not in both.
	Files []RemoteFile
}

// RemoteFile is the content of a file an rclone option points to.
type RemoteFile struct {
	// Option is the upper-case name of the option ("KEY_FILE").
	Option  string
	Content string
	// Secret: the content must not reach logs or the UI either.
	Secret bool
}

// Runtime is what talks to the storage of a kind. Runtimes live outside
// this package (they need the protocol's SDK) and are attached to the
// registry at startup.
type Runtime interface {
	// Test checks that the target works and returns its checked profile.
	Test(ctx context.Context, t Target) (TestResult, error)
	// Remote describes a location of the target for rclone.
	Remote(ctx context.Context, t Target, loc Location) (Remote, error)
}

// RemoteKeyChecker validates customer-key use by the external job executor,
// whose transport can differ from the runtime's native object transport.
type RemoteKeyChecker interface {
	CheckRemoteKey(field string) error
}

// BucketProber is a Runtime of a kind with buckets that checks the features
// of a bucket of a saved connection against the server: matrix is the
// provider's, the result is the bucket's profile with its params.
type BucketProber interface {
	ProbeBucket(ctx context.Context, connID, bucket string, matrix []Feature) ([]Feature, error)
}

// RootResolver is the Runtime of a LoginRootKind. ResolveRoot is where the
// paths of t start in the storage of its StorageKey as the server resolves
// it (the login folder as an absolute path), in the form of StorageRoot. It
// logs in when the runtime has not learned the folder before; an error is
// what logging in failed with.
type RootResolver interface {
	ResolveRoot(ctx context.Context, t Target) (string, error)
}
