package s3x

import (
	"testing"

	"octobucket/backend/internal/provider/aws"
	"octobucket/backend/internal/provider/b2"
	"octobucket/backend/internal/provider/custom"
	"octobucket/backend/internal/provider/hetzner"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/r2"
	"octobucket/backend/internal/provider/rustfs"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// testRegistry is what provider/builtin registers for S3 (which imports
// this package, so its tests cannot use it), with the factory of this
// runtime, and the testdir kind as a kind of another kind.
func testRegistry(t testing.TB) *source.Registry {
	t.Helper()
	reg, err := source.NewRegistry([]source.Kind{s3kind.Kind{}, testdir.Kind{}},
		hetzner.New(), aws.New(), r2.New(), b2.New(), minio.New(), rustfs.New(), custom.New(),
		testdir.New())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	err = reg.SetRuntimeFactory(s3kind.KindID, func(env source.Env) (source.Runtime, error) {
		return NewRuntime(NewClients(env.Conns, env.Registry)), nil
	})
	if err != nil {
		t.Fatalf("SetRuntimeFactory: %v", err)
	}
	return reg
}
