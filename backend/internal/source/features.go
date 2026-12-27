package source

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// FeatureID names a feature of the shared vocabulary every provider's matrix
// covers.
type FeatureID string

const (
	FeatureBuckets    FeatureID = "buckets"
	FeatureBrowse     FeatureID = "browse"
	FeatureTransfers  FeatureID = "transfers"
	FeatureServerCopy FeatureID = "serverCopy"
	// FeatureMove is moving objects within a connection (copy.* with mode
	// move); it needs serverCopy.
	FeatureMove FeatureID = "move"
	// FeatureReplaceFiles is writing over an existing file or object
	// (uploads and copies with onConflict replace).
	FeatureReplaceFiles FeatureID = "replaceFiles"
	// FeatureDeleteFolders is deleting a folder with everything in it.
	FeatureDeleteFolders FeatureID = "deleteFolders"
	FeatureSync          FeatureID = "sync"
	// FeatureSyncKeys is customer keys (sseC) on a bucket side of a sync
	// job; it needs sseC.
	FeatureSyncKeys      FeatureID = "syncKeys"
	FeatureVersioning    FeatureID = "versioning"
	FeatureDeleteMarkers FeatureID = "deleteMarkers"
	FeatureObjectLock    FeatureID = "objectLock"
	FeatureLifecycle     FeatureID = "lifecycle"
	FeaturePolicies      FeatureID = "policies"
	// FeatureKeyGrants is giving an access key of the provider access to a
	// bucket through its policy (bucket.addKeyGrant); it needs policies.
	FeatureKeyGrants        FeatureID = "keyGrants"
	FeatureMultipartUploads FeatureID = "multipartUploads"
	FeatureStorageClasses   FeatureID = "storageClasses"
	FeatureSSEC             FeatureID = "sseC"
)

// Features lists the vocabulary in display order.
func Features() []FeatureID {
	return []FeatureID{
		FeatureBuckets, FeatureBrowse, FeatureTransfers, FeatureServerCopy, FeatureMove,
		FeatureReplaceFiles, FeatureDeleteFolders, FeatureSync,
		FeatureSyncKeys,
		FeatureVersioning, FeatureDeleteMarkers, FeatureObjectLock, FeatureLifecycle,
		FeaturePolicies, FeatureKeyGrants, FeatureMultipartUploads, FeatureStorageClasses, FeatureSSEC,
	}
}

type Status string

const (
	StatusSupported Status = "supported"
	// StatusPartial means available with limits the reason names.
	StatusPartial Status = "partial"
	// StatusDisabled means the provider can, but the bucket's own settings
	// forbid it; the user can change them.
	StatusDisabled    Status = "disabled"
	StatusUnsupported Status = "unsupported"
	StatusUnknown     Status = "unknown"
)

// Origin tells where a feature's status comes from.
type Origin string

const (
	// OriginMatrix is the provider's documentation.
	OriginMatrix Origin = "matrix"
	// OriginProbe is a check against the server.
	OriginProbe Origin = "probe"
)

// Feature is one entry of a profile. Clients show Reason through their own
// translation of the code and read Params (keys in params.go) instead of
// deciding anything of their own.
type Feature struct {
	ID     FeatureID      `json:"id"`
	Status Status         `json:"status"`
	Reason Reason         `json:"reason,omitempty"`
	Source Origin         `json:"source"`
	Params map[string]any `json:"params,omitempty"`
}

// Merge applies what a probe found to the matrix: the server refusing a
// feature always wins; a working API confirms an unknown feature; partial
// stays partial (the probe only shows the API exists). A documented
// unsupported feature stays so: probes only read, and a server may answer
// the read without implementing the write (R2 answers GetBucketVersioning
// but not PutBucketVersioning). Features the probe has no answer for keep the
// matrix entry.
func Merge(matrix, probed []Feature) []Feature {
	out := cloneFeatures(matrix)
	for _, p := range probed {
		i := slices.IndexFunc(out, func(f Feature) bool { return f.ID == p.ID })
		if i < 0 {
			continue
		}
		f := &out[i]
		switch p.Status {
		case StatusUnsupported:
			f.Status, f.Reason, f.Params = StatusUnsupported, p.Reason, nil
		case StatusDisabled:
			f.Status, f.Reason = StatusDisabled, p.Reason
		case StatusSupported:
			if f.Status == StatusUnsupported {
				continue
			}
			if f.Status == StatusUnknown {
				f.Status, f.Reason = StatusSupported, ""
			}
		default:
			continue
		}
		f.Source = OriginProbe
	}
	return out
}

// checkMatrix requires a feature of the vocabulary at most once, with a
// status a provider can document and a known reason; partial needs a reason.
// A feature the matrix leaves out does not apply (orderMatrix).
func checkMatrix(m []Feature) error {
	seen := make(map[FeatureID]bool, len(m))
	var errs []error
	for _, f := range m {
		switch {
		case !slices.Contains(Features(), f.ID):
			errs = append(errs, fmt.Errorf("unknown feature %q", f.ID))
		case seen[f.ID]:
			errs = append(errs, fmt.Errorf("feature %s listed twice", f.ID))
		}
		seen[f.ID] = true
		switch f.Status {
		case StatusSupported, StatusPartial, StatusUnsupported, StatusUnknown:
		default:
			errs = append(errs, fmt.Errorf("%s: status %q", f.ID, f.Status))
		}
		if f.Reason != "" && !slices.Contains(Reasons(), f.Reason) {
			errs = append(errs, fmt.Errorf("%s: unknown reason %q", f.ID, f.Reason))
		}
		if f.Status == StatusPartial && f.Reason == "" {
			errs = append(errs, fmt.Errorf("%s: partial without a reason", f.ID))
		}
	}
	return errors.Join(errs...)
}

// orderMatrix puts a checked matrix in display order, with every feature of
// the vocabulary: one it leaves out is unsupported, as not applicable to the
// kind of storage, so that a kind lists only the features that concern it.
func orderMatrix(m []Feature) []Feature {
	out := make([]Feature, 0, len(Features()))
	for _, id := range Features() {
		f := Feature{ID: id, Status: StatusUnsupported, Reason: ReasonNotApplicable}
		if i := slices.IndexFunc(m, func(f Feature) bool { return f.ID == id }); i >= 0 {
			f = m[i]
		}
		f.Source = OriginMatrix
		f.Params = maps.Clone(f.Params)
		out = append(out, f)
	}
	return out
}

func cloneFeatures(fs []Feature) []Feature {
	out := slices.Clone(fs)
	for i := range out {
		out[i].Params = maps.Clone(out[i].Params)
	}
	return out
}
