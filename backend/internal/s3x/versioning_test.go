package s3x

import (
	"context"
	"testing"

	"octobucket/backend/internal/s3kind"
)

type alwaysOn struct{ s3kind.Default }

func (alwaysOn) VersioningLimits() s3kind.VersioningLimits {
	return s3kind.VersioningLimits{CanSuspend: false}
}

func TestSetVersioningRefusesToSuspend(t *testing.T) {
	err := SetVersioning(context.Background(), nil, alwaysOn{}, "b", "Suspended")
	if got, want := kindDetail(err), "validation:status:"+VersioningCannotSuspend; got != want {
		t.Errorf("SetVersioning(Suspended) on a provider that cannot suspend = %q, want %q (%v)", got, want, err)
	}
}
