// Package minio is a self-hosted MinIO server.
package minio

import (
	"encoding/hex"
	"strings"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

const ID = "minio"

type minio struct{}

func New() s3kind.Provider { return minio{} }

func (minio) ID() string { return ID }

func (minio) Kind() source.KindID { return s3kind.KindID }

func (minio) Matrix() []source.Feature {
	return []source.Feature{
		{ID: source.FeatureBuckets, Status: source.StatusSupported},
		{ID: source.FeatureBrowse, Status: source.StatusSupported},
		{ID: source.FeatureTransfers, Status: source.StatusSupported},
		{ID: source.FeatureServerCopy, Status: source.StatusSupported},
		s3kind.MoveFeature(quirks{}),
		{ID: source.FeatureReplaceFiles, Status: source.StatusSupported},
		{ID: source.FeatureDeleteFolders, Status: source.StatusSupported},
		{ID: source.FeatureSync, Status: source.StatusSupported},
		s3kind.SyncKeysFeature(),
		{ID: source.FeatureVersioning, Status: source.StatusSupported},
		{ID: source.FeatureDeleteMarkers, Status: source.StatusSupported,
			Reason: source.ReasonMarkersDoNotStack},
		{ID: source.FeatureObjectLock, Status: source.StatusSupported},
		{ID: source.FeatureLifecycle, Status: source.StatusPartial,
			Reason: source.ReasonLifecycleNoAbortIncomplete},
		{ID: source.FeaturePolicies, Status: source.StatusSupported},
		s3kind.KeyGrantsFeature(quirks{}),
		{ID: source.FeatureMultipartUploads, Status: source.StatusSupported},
		{ID: source.FeatureStorageClasses, Status: source.StatusPartial,
			Reason: source.ReasonStorageClassesSubset,
			Params: map[string]any{source.ParamClasses: []string{"STANDARD", "REDUCED_REDUNDANCY"}}},
		{ID: source.FeatureSSEC, Status: source.StatusSupported, Reason: source.ReasonSSECHTTPSOnly},
	}
}

func (minio) Quirks() s3kind.Quirks { return quirks{} }

func (minio) Info() source.Info {
	return source.Info{
		Name:    source.Text{Key: "provider.minio.name", Text: "MinIO"},
		Hint:    source.Text{Key: "provider.minio.hint", Text: "Self-hosted server"},
		Badge:   "MN",
		KeysURL: "https://min.io/docs/minio/linux/administration/identity-access-management/minio-user-management.html",
	}
}

func (minio) Preset() s3kind.Preset {
	return s3kind.Preset{
		Regions:          []s3kind.Region{},
		DefaultRegion:    "us-east-1",
		EndpointRequired: true,
		PathStyle:        true,
	}
}

type quirks struct {
	s3kind.Default
}

func (quirks) RcloneProvider() string { return "Minio" }

// LifecycleLimits leave out aborting incomplete uploads: MinIO accepts the
// action and stores the rule without it.
func (q quirks) LifecycleLimits() s3kind.LifecycleLimits {
	l := q.Default.LifecycleLimits()
	l.AbortIncomplete = false
	return l
}

func (quirks) ConditionalWrites() s3kind.ConditionalWrites {
	return s3kind.ConditionalWrites{Put: true, CompleteMultipart: true}
}

func (quirks) ConditionalPartCopy() bool { return true }

// IsWrittenETag also takes the sealed form of an ETag: a HEAD of an SSE-C
// object whose key ends in "/" answers with all 48 bytes of the encrypted
// ETag, while the write, GET and listings answer with its last 16 bytes, the
// ETag MinIO shows for the object (seen on PutObject and CopyObject, with and
// without a body, in versioned and unversioned buckets).
func (quirks) IsWrittenETag(head, written string) bool {
	if head == written {
		return true
	}
	return len(written) == 32 && len(head) == 96 && strings.HasSuffix(head, written) && isHex(head)
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}
