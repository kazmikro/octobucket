// Package custom is any S3-compatible server the user names the endpoint of.
package custom

import (
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

const ID = "custom"

type custom struct{}

func New() s3kind.Provider { return custom{} }

func (custom) ID() string { return ID }

func (custom) Kind() source.KindID { return s3kind.KindID }

// Matrix knows nothing of the server beyond buckets and objects until the
// probe asks it.
func (custom) Matrix() []source.Feature {
	return []source.Feature{
		{ID: source.FeatureBuckets, Status: source.StatusSupported},
		{ID: source.FeatureBrowse, Status: source.StatusSupported},
		{ID: source.FeatureTransfers, Status: source.StatusSupported},
		{ID: source.FeatureServerCopy, Status: source.StatusSupported},
		s3kind.MoveFeature(s3kind.Default{}),
		{ID: source.FeatureReplaceFiles, Status: source.StatusSupported},
		{ID: source.FeatureDeleteFolders, Status: source.StatusSupported},
		{ID: source.FeatureSync, Status: source.StatusSupported},
		s3kind.SyncKeysFeature(),
		{ID: source.FeatureVersioning, Status: source.StatusUnknown},
		{ID: source.FeatureDeleteMarkers, Status: source.StatusUnknown},
		{ID: source.FeatureObjectLock, Status: source.StatusUnknown},
		{ID: source.FeatureLifecycle, Status: source.StatusUnknown},
		{ID: source.FeaturePolicies, Status: source.StatusUnknown},
		s3kind.KeyGrantsFeature(s3kind.Default{}),
		{ID: source.FeatureMultipartUploads, Status: source.StatusUnknown},
		{ID: source.FeatureStorageClasses, Status: source.StatusUnknown},
		{ID: source.FeatureSSEC, Status: source.StatusUnknown},
	}
}

func (custom) Quirks() s3kind.Quirks { return s3kind.Default{} }

func (custom) Info() source.Info {
	return source.Info{
		Name:  source.Text{Key: "provider.custom.name", Text: "Other S3-compatible"},
		Hint:  source.Text{Key: "provider.custom.hint", Text: "Any endpoint"},
		Badge: "…",
	}
}

func (custom) Preset() s3kind.Preset {
	return s3kind.Preset{
		Regions:          []s3kind.Region{},
		DefaultRegion:    "us-east-1",
		EndpointRequired: true,
		PathStyle:        true,
	}
}
