package s3kind

import (
	"maps"
	"slices"

	"octobucket/backend/internal/source"
)

// WithParams is WithParams with the quirks of p, outside the profile of a
// bucket; a provider that is not an S3 one keeps fs as it is.
func (Kind) WithParams(p source.Provider, fs []source.Feature) []source.Feature {
	sp, ok := p.(Provider)
	if !ok {
		return fs
	}
	return WithParams(fs, sp.Quirks(), "")
}

// WithParams fills in the params of the features that are not unsupported:
// the quirks' values, plus defaults for what the matrix leaves out.
// bucketARN is "" outside the profile of a bucket.
func WithParams(fs []source.Feature, q Quirks, bucketARN string) []source.Feature {
	out := slices.Clone(fs)
	for i := range out {
		f := &out[i]
		if f.Status == source.StatusUnsupported {
			f.Params = nil
			continue
		}
		defaults, fixed := params(f.ID, q, bucketARN)
		p := make(map[string]any, len(defaults)+len(f.Params)+len(fixed))
		maps.Copy(p, defaults)
		maps.Copy(p, f.Params)
		maps.Copy(p, fixed)
		f.Params = nil
		if len(p) > 0 {
			f.Params = p
		}
	}
	return out
}

// MoveFeature is the move entry of a provider's matrix: a move removes a
// copied source only on the condition that it is still the object copied
// (ConditionalDelete).
func MoveFeature(q Quirks) source.Feature {
	if q.ConditionalDelete() {
		return source.Feature{ID: source.FeatureMove, Status: source.StatusSupported}
	}
	return source.Feature{ID: source.FeatureMove, Status: source.StatusUnsupported,
		Reason: source.ReasonMoveNeedsConditionalDelete}
}

// SyncKeysFeature is the syncKeys entry of every S3 matrix: rclone, which
// runs the jobs, sends a customer key on along a redirect, so the S3
// runtime refuses keys in jobs (s3x.Runtime.CheckRemoteKey).
func SyncKeysFeature() source.Feature {
	return source.Feature{ID: source.FeatureSyncKeys, Status: source.StatusUnsupported,
		Reason: source.ReasonKeysForwardedOnRedirect}
}

// Aborting unfinished uploads older than some days (bucket.abortUploads):
// what a client suggests, and the most days the backend accepts.
const (
	AbortUploadsDays    = 7
	MaxAbortUploadsDays = 3650
)

// params of a feature: defaults a matrix can override, and what the quirks
// fix.
func params(id source.FeatureID, q Quirks, bucketARN string) (defaults, fixed map[string]any) {
	switch id {
	case source.FeatureVersioning:
		return nil, map[string]any{source.ParamCanSuspend: q.VersioningLimits().CanSuspend}
	case source.FeatureLifecycle:
		l := q.LifecycleLimits()
		defaults := map[string]any{source.ParamEmptyByRules: true}
		fixed := map[string]any{
			source.ParamAbortIncomplete:  l.AbortIncomplete,
			source.ParamMaxDays:          l.MaxDays,
			source.ParamMaxNewerVersions: l.MaxNewerVersions,
			source.ParamTagFilters:       l.TagFilters,
			source.ParamNoncurrent:       l.Noncurrent,
		}
		return defaults, fixed
	case source.FeatureObjectLock:
		l := q.LockLimits()
		return nil, map[string]any{
			source.ParamModes:    slices.Clone(l.Modes),
			source.ParamMaxDays:  l.MaxDays,
			source.ParamMaxYears: l.MaxYears,
		}
	case source.FeatureMultipartUploads:
		return nil, map[string]any{
			source.ParamOlderThanDays:    AbortUploadsDays,
			source.ParamMaxOlderThanDays: MaxAbortUploadsDays,
		}
	case source.FeatureKeyGrants:
		kp := q.KeyPrincipals()
		if kp == nil {
			return nil, nil
		}
		return nil, map[string]any{
			source.ParamFields: kp.Fields(),
			source.ParamLevels: KeyGrantLevels(),
		}
	case source.FeaturePolicies:
		fixed := map[string]any{
			source.ParamCustomerKeyPolicy: q.CustomerKeyPolicy(),
			source.ParamDelaySeconds:      int(q.PolicyDelay().Seconds()),
		}
		if bucketARN != "" {
			fixed[source.ParamARN] = bucketARN
		}
		return nil, fixed
	}
	return nil, nil
}
