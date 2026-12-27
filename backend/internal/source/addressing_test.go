package source

import (
	"context"
	"testing"
)

type (
	plainRuntime   struct{ Runtime }
	bucketsRuntime struct{ Runtime }
	filesRuntime   struct{ Runtime }
	bothRuntime    struct{ Runtime }
)

func (bucketsRuntime) Buckets(context.Context, string) (Buckets, error) { return nil, nil }

func (filesRuntime) Files(context.Context, Target) (Files, error) { return nil, nil }

func (bothRuntime) Buckets(context.Context, string) (Buckets, error) { return nil, nil }

func (bothRuntime) Files(context.Context, Target) (Files, error) { return nil, nil }

func TestAddressingOf(t *testing.T) {
	matrix := func(buckets, browse Status) []Feature {
		return []Feature{{ID: FeatureBuckets, Status: buckets}, {ID: FeatureBrowse, Status: browse}}
	}
	tests := []struct {
		name        string
		giveMatrix  []Feature
		giveRuntime Runtime
		want        Addressing
	}{
		{"buckets", matrix(StatusSupported, StatusSupported), bucketsRuntime{}, AddressingBuckets},
		{"undocumented buckets", matrix(StatusUnknown, StatusUnknown), bucketsRuntime{}, AddressingBuckets},
		{"buckets win over files", matrix(StatusPartial, StatusSupported), bothRuntime{}, AddressingBuckets},
		{"buckets without a runtime of buckets", matrix(StatusSupported, StatusSupported), plainRuntime{},
			AddressingNone},
		{"buckets without a runtime", matrix(StatusSupported, StatusSupported), nil, AddressingNone},
		{"buckets of a runtime with files only", matrix(StatusSupported, StatusSupported), filesRuntime{},
			AddressingPaths},
		{"paths", matrix(StatusUnsupported, StatusSupported), filesRuntime{}, AddressingPaths},
		{"paths of a runtime with both", matrix(StatusUnsupported, StatusSupported), bothRuntime{},
			AddressingPaths},
		{"browse without files", matrix(StatusUnsupported, StatusSupported), bucketsRuntime{}, AddressingNone},
		{"files without browse", matrix(StatusUnsupported, StatusUnsupported), filesRuntime{}, AddressingNone},
		{"no matrix", nil, bothRuntime{}, AddressingNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AddressingOf(tt.giveMatrix, tt.giveRuntime); got != tt.want {
				t.Errorf("AddressingOf() = %q, want %q", got, tt.want)
			}
		})
	}
}

func (bucketsRuntime) TargetBuckets(context.Context, Target) (Buckets, error) { return nil, nil }
func (bothRuntime) TargetBuckets(context.Context, Target) (Buckets, error)    { return nil, nil }
