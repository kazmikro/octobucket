// Package builtin is the one place that lists the kinds and the providers
// Octobucket offers and says how the runtime of each kind is built: the
// composition root of the storage kinds. The core starts the runtimes
// (source.Registry.Start) once it has the saved connections.
package builtin

import (
	"slices"
	"time"

	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/ftpx"
	"octobucket/backend/internal/provider/aws"
	"octobucket/backend/internal/provider/b2"
	"octobucket/backend/internal/provider/custom"
	"octobucket/backend/internal/provider/ftpserver"
	"octobucket/backend/internal/provider/hetzner"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/r2"
	"octobucket/backend/internal/provider/rustfs"
	"octobucket/backend/internal/provider/sftpserver"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/sftpx"
	"octobucket/backend/internal/source"
)

// Registry lists the kinds and the providers, in the order the UI offers
// them, with the factories of the runtimes of the kinds.
func Registry() *source.Registry {
	reg := mustRegistry([]source.Kind{s3kind.Kind{}, ftpkind.Kind{}, sftpkind.Kind{}},
		append(s3List(), otherList()...)...)
	mustFactory(reg, s3kind.KindID, s3Runtime)
	mustFactory(reg, ftpkind.KindID, ftpRuntime)
	mustFactory(reg, sftpkind.KindID, sftpRuntime)
	return reg
}

// DebugRegistry is Registry plus the untested providers and the testdir kind,
// for a backend started with -debug-api; opts set the knobs of its fakes.
func DebugRegistry(opts ...DebugOption) *source.Registry {
	reg := mustRegistry([]source.Kind{s3kind.Kind{}, ftpkind.Kind{}, sftpkind.Kind{}, testdir.Kind{}},
		append(append(s3DebugList(), otherList()...), testList()...)...)
	mustFactory(reg, s3kind.KindID, s3Runtime)
	mustFactory(reg, ftpkind.KindID, ftpRuntime)
	mustFactory(reg, sftpkind.KindID, sftpRuntime)
	mustFactory(reg, testdir.KindID, func(env source.Env) (source.Runtime, error) {
		all := append(slices.Clone(opts), testdir.WithConnections(env.Conns, env.Secrets))
		return testdir.NewRuntime(env.Registry, all...), nil
	})
	return reg
}

// DebugOption is a knob of the fakes of the debug registry (tests).
type DebugOption = testdir.Option

// WithTokenLifetime sets how long the access tokens of the fake
// authorization server of testsignin live.
func WithTokenLifetime(d time.Duration) DebugOption { return testdir.WithTokenLifetime(d) }

// WithTokenDelay holds every refresh at the fake authorization server back.
func WithTokenDelay(d time.Duration) DebugOption { return testdir.WithTokenDelay(d) }

// WithThrottle makes every n-th call of the files of the test folders with
// paths ask to wait, as a rate limit does.
func WithThrottle(n int) DebugOption { return testdir.WithThrottle(n) }

func s3Runtime(env source.Env) (source.Runtime, error) {
	return s3x.NewRuntime(s3x.NewClients(env.Conns, env.Registry)), nil
}

func ftpRuntime(env source.Env) (source.Runtime, error) {
	return ftpx.NewRuntime(env.Registry), nil
}

func sftpRuntime(env source.Env) (source.Runtime, error) {
	return sftpx.NewRuntime(env.Registry), nil
}

// otherList are the providers of kinds other than S3.
func otherList() []source.Provider {
	return []source.Provider{ftpserver.New(), sftpserver.New()}
}

// testList are the providers of the testdir kind, offered with -debug-api
// only.
func testList() []source.Provider {
	return []source.Provider{testdir.New(), testdir.NewPaths(), testdir.NewTrust(), testdir.NewSignIn()}
}

func mustFactory(reg *source.Registry, k source.KindID, f source.RuntimeFactory) {
	if err := reg.SetRuntimeFactory(k, f); err != nil {
		panic("builtin: " + err.Error())
	}
}

func s3List() []source.Provider {
	return []source.Provider{
		hetzner.New(), aws.New(), r2.New(), b2.New(), minio.New(), rustfs.New(), custom.New(),
	}
}

// s3DebugList adds the providers not yet checked against the real service
// (none now): until then they are not offered to users.
func s3DebugList() []source.Provider { return s3List() }

func mustRegistry(kinds []source.Kind, providers ...source.Provider) *source.Registry {
	reg, err := source.NewRegistry(kinds, providers...)
	if err != nil {
		// A defect of the lists above, which the tests of this package reveal.
		panic("builtin: " + err.Error())
	}
	return reg
}
