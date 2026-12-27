// Package rustfs is a self-hosted RustFS server.
package rustfs

import (
	"errors"
	"strings"

	"github.com/aws/smithy-go"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

const ID = "rustfs"

type rustfs struct{}

func New() s3kind.Provider { return rustfs{} }

func (rustfs) ID() string { return ID }

func (rustfs) Kind() source.KindID { return s3kind.KindID }

// Matrix is what RustFS 1.0.7 does on the test stand (deploy/rustfs): delete
// markers stack as on AWS, lifecycle rules keep every action, and of the
// storage classes only these two are taken (others: 400).
func (rustfs) Matrix() []source.Feature {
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
		{ID: source.FeatureDeleteMarkers, Status: source.StatusSupported},
		{ID: source.FeatureObjectLock, Status: source.StatusSupported},
		{ID: source.FeatureLifecycle, Status: source.StatusSupported},
		{ID: source.FeaturePolicies, Status: source.StatusSupported},
		s3kind.KeyGrantsFeature(quirks{}),
		{ID: source.FeatureMultipartUploads, Status: source.StatusSupported},
		{ID: source.FeatureStorageClasses, Status: source.StatusPartial,
			Reason: source.ReasonStorageClassesSubset,
			Params: map[string]any{source.ParamClasses: []string{"STANDARD", "REDUCED_REDUNDANCY"}}},
		{ID: source.FeatureSSEC, Status: source.StatusSupported},
	}
}

func (rustfs) Quirks() s3kind.Quirks { return quirks{} }

func (rustfs) Info() source.Info {
	return source.Info{
		Name:    source.Text{Key: "provider.rustfs.name", Text: "RustFS"},
		Hint:    source.Text{Key: "provider.rustfs.hint", Text: "Self-hosted server"},
		Badge:   "RF",
		KeysURL: "https://docs.rustfs.com/",
	}
}

func (rustfs) Preset() s3kind.Preset {
	return s3kind.Preset{
		Regions:          []s3kind.Region{},
		DefaultRegion:    "us-east-1",
		EndpointRequired: true,
		// Without RUSTFS_SERVER_DOMAINS the server routes path-style requests only.
		PathStyle: true,
	}
}

type quirks struct {
	s3kind.Default
}

// The conditions below were each seen refusing with 412 on the stand:
// If-None-Match and If-Match on PutObject, If-None-Match on
// CompleteMultipartUpload and CopyObject, the source ETag on every
// UploadPartCopy, and If-Match on DeleteObject.
func (quirks) ConditionalWrites() s3kind.ConditionalWrites {
	return s3kind.ConditionalWrites{Put: true, CompleteMultipart: true, CopyHeader: "If-None-Match"}
}

func (quirks) ConditionalPartCopy() bool { return true }

func (quirks) ConditionalDelete() bool { return true }

// CustomerKeyPolicy is true: a policy denying PutObject without
// s3:x-amz-server-side-encryption-customer-algorithm refused an upload
// without a key and let one with a key through.
func (quirks) CustomerKeyPolicy() bool { return true }

// ClassifyError recognizes the refusal of a session token RustFS cannot
// read: it answers InvalidRequest "invalid token…" where AWS and MinIO
// answer InvalidToken (seen with a tampered STS token).
func (quirks) ClassifyError(err error) *rpc.Error {
	var ae smithy.APIError
	if !errors.As(err, &ae) || ae.ErrorCode() != "InvalidRequest" ||
		!strings.HasPrefix(ae.ErrorMessage(), "invalid token") {
		return nil
	}
	return rpc.Errorf(rpc.KindAuth, "the session token was refused: %s", ae.ErrorMessage())
}
