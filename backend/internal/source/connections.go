package source

import (
	"context"
	"errors"

	"octobucket/backend/internal/creds"
)

// Connections is how a runtime reaches the saved connections; conn.Manager
// implements it.
type Connections interface {
	// Saved is a saved connection without its secrets (Secrets nil): it
	// reads no keyring.
	Saved(connID string) (Target, error)
	// Target is a saved connection with its secrets, read from the keyring.
	Target(ctx context.Context, connID string) (Target, error)
}

// SecretWriter is how a runtime replaces secrets it renewed itself (an
// access token it refreshed): only while the stored values are still prev.
// A name of prev or next that is not stored counts as an empty value; next
// holds the new values, none of them empty. It tells no runtime that the
// connection changed (no Forget): the runtime that writes updates what it
// keeps itself.
type SecretWriter interface {
	ReplaceSecrets(ctx context.Context, connID string, prev, next map[string]creds.Secret) error
}

// ErrSecretsChanged is the stored secrets that are not prev any more (the
// user signed in again, another refresh won): read the Target again.
var ErrSecretsChanged = errors.New("the stored secrets changed")

// Env is what the core gives the runtimes it starts.
type Env struct {
	Registry *Registry
	Conns    Connections
	// Secrets is nil where nothing may be written (tests of the registry).
	Secrets SecretWriter
}

// RuntimeFactory builds the runtime of a kind once the core can give it an
// Env. It keeps Env.Conns for its calls and reads no connection while it
// builds.
type RuntimeFactory func(env Env) (Runtime, error)

// Forgetter is a runtime that keeps something per connection (clients,
// regions, sessions): Forget tells it that the connection changed or is gone.
type Forgetter interface {
	Forget(connID string)
}
