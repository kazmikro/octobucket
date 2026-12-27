package s3kind

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/source"
)

type slowPolicies struct{ Default }

func (slowPolicies) PolicyDelay() time.Duration { return 30 * time.Second }
func (slowPolicies) CustomerKeyPolicy() bool    { return true }

type limited struct{ Default }

func (limited) LifecycleLimits() LifecycleLimits {
	l := Default{}.LifecycleLimits()
	l.AbortIncomplete = false
	l.TagFilters = false
	return l
}

func (limited) VersioningLimits() VersioningLimits { return VersioningLimits{CanSuspend: false} }

func TestWithParamsFromLimits(t *testing.T) {
	matrix := []source.Feature{
		{ID: source.FeatureVersioning, Status: source.StatusPartial},
		{ID: source.FeatureLifecycle, Status: source.StatusPartial},
	}
	tests := []struct {
		name        string
		give        Quirks
		wantSuspend bool
		wantAbort   bool
		wantTags    bool
	}{
		{"plain S3", Default{}, true, true, true},
		{"limited", limited{}, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := WithParams(matrix, tt.give, "")
			if v := got[0].Params[source.ParamCanSuspend]; v != tt.wantSuspend {
				t.Errorf("WithParams() versioning canSuspend = %v, want %v", v, tt.wantSuspend)
			}
			if v := got[1].Params[source.ParamAbortIncomplete]; v != tt.wantAbort {
				t.Errorf("WithParams() lifecycle abortIncomplete = %v, want %v", v, tt.wantAbort)
			}
			if v := got[1].Params[source.ParamTagFilters]; v != tt.wantTags {
				t.Errorf("WithParams() lifecycle tagFilters = %v, want %v", v, tt.wantTags)
			}
		})
	}
}

func TestWithParams(t *testing.T) {
	matrix := []source.Feature{
		{ID: source.FeatureVersioning, Status: source.StatusPartial,
			Reason: source.ReasonVersioningAlwaysOn},
		{ID: source.FeatureLifecycle, Status: source.StatusSupported},
		{ID: source.FeatureObjectLock, Status: source.StatusUnknown},
		{ID: source.FeaturePolicies, Status: source.StatusSupported},
		{ID: source.FeatureStorageClasses, Status: source.StatusUnsupported,
			Params: map[string]any{source.ParamClasses: []string{"STANDARD"}}},
		{ID: source.FeatureSync, Status: source.StatusSupported},
		{ID: source.FeatureMultipartUploads, Status: source.StatusSupported},
	}
	got := WithParams(matrix, slowPolicies{}, "arn:aws:s3:::b")
	want := []map[string]any{
		{source.ParamCanSuspend: true},
		{source.ParamAbortIncomplete: true, source.ParamEmptyByRules: true,
			source.ParamMaxDays: int32(36500), source.ParamMaxNewerVersions: int32(100),
			source.ParamTagFilters: true, source.ParamNoncurrent: true},
		{source.ParamModes: []string{"GOVERNANCE", "COMPLIANCE"},
			source.ParamMaxDays: int32(36500), source.ParamMaxYears: int32(100)},
		{source.ParamARN: "arn:aws:s3:::b", source.ParamCustomerKeyPolicy: true,
			source.ParamDelaySeconds: 30},
		nil,
		nil,
		{source.ParamOlderThanDays: AbortUploadsDays, source.ParamMaxOlderThanDays: MaxAbortUploadsDays},
	}
	for i, f := range got {
		if diff := cmp.Diff(want[i], f.Params); diff != "" {
			t.Errorf("WithParams() %s params mismatch (-want +got):\n%s", f.ID, diff)
		}
	}
	if matrix[1].Params != nil {
		t.Errorf("WithParams() set matrix[1].Params = %v, want the matrix unchanged", matrix[1].Params)
	}
	if matrix[4].Params == nil {
		t.Error("WithParams() cleared matrix[4].Params, want the matrix unchanged")
	}
	pol := WithParams(matrix, Default{}, "")[3].Params
	if _, ok := pol[source.ParamARN]; ok {
		t.Errorf("WithParams(no bucket) policies params = %v, want no ARN", pol)
	}
}
