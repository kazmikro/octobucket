// Package r2 is Cloudflare R2.
package r2

import (
	"regexp"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

const ID = "r2"

type r2 struct{}

func New() s3kind.Provider { return r2{} }

func (r2) ID() string { return ID }

func (r2) Kind() source.KindID { return s3kind.KindID }

// Matrix is as checked on R2 (EU jurisdiction, 2026-11): versioning, Object
// Lock, policies and object tags are NotImplemented on write, although
// GetBucketVersioning and GetObjectLockConfiguration answer; lifecycle takes
// expiration, aborting uploads and transitions to STANDARD_IA; storage
// classes beyond STANDARD and STANDARD_IA are InvalidStorageClass.
// Buckets of a jurisdiction are only seen on its endpoint (Preset), the
// default endpoint lists none of them; the region cannot select it (signing
// takes only auto and the location hints).
func (r2) Matrix() []source.Feature {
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
		{ID: source.FeatureVersioning, Status: source.StatusUnsupported},
		{ID: source.FeatureDeleteMarkers, Status: source.StatusUnsupported},
		{ID: source.FeatureObjectLock, Status: source.StatusUnsupported,
			Reason: source.ReasonLockOutsideS3API},
		{ID: source.FeatureLifecycle, Status: source.StatusPartial,
			Reason: source.ReasonLifecycleExpirationOnly},
		{ID: source.FeaturePolicies, Status: source.StatusUnsupported,
			Reason: source.ReasonPoliciesViaAPITokens},
		s3kind.KeyGrantsFeature(quirks{}),
		{ID: source.FeatureMultipartUploads, Status: source.StatusSupported},
		{ID: source.FeatureStorageClasses, Status: source.StatusPartial,
			Reason: source.ReasonStorageClassesSubset,
			Params: map[string]any{source.ParamClasses: []string{"STANDARD", "STANDARD_IA"}}},
		{ID: source.FeatureSSEC, Status: source.StatusSupported, Reason: source.ReasonSSECEmptyPlain},
	}
}

func (r2) Quirks() s3kind.Quirks { return quirks{} }

func (r2) Info() source.Info {
	return source.Info{
		Name:    source.Text{Key: "provider.r2.name", Text: "Cloudflare R2"},
		Hint:    source.Text{Key: "provider.r2.hint", Text: "Account ID + API token"},
		Badge:   "R2",
		KeysURL: "https://developers.cloudflare.com/r2/api/tokens/",
	}
}

// ProblemAccountIDInvalid is an account ID that is not 32 hex digits.
const ProblemAccountIDInvalid = "accountIdInvalid"

var accountID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (r2) Problems() []string { return []string{ProblemAccountIDInvalid} }

func (r2) Preset() s3kind.Preset {
	return s3kind.Preset{
		Regions:          []s3kind.Region{{ID: "auto", Name: "Automatic"}},
		DefaultRegion:    "auto",
		EndpointTemplate: "https://{accountId}{jurisdiction}.r2.cloudflarestorage.com",
		Params: []s3kind.Param{
			{ID: "accountId", Required: true, Pattern: accountID, Problem: ProblemAccountIDInvalid,
				Label: source.Text{Key: "field.r2.accountId", Text: "Account ID"}},
			{ID: "jurisdiction",
				Label: source.Text{Key: "field.r2.jurisdiction", Text: "Jurisdiction"},
				Choices: []s3kind.ParamChoice{
					{ID: "default", Name: "Default"},
					{ID: "eu", Name: "European Union", Value: ".eu"},
					{ID: "fedramp", Name: "FedRAMP", Value: ".fedramp"},
				}},
		},
		DerivedHint: source.Text{Key: "field.r2.endpoint.derived", Text: "Filled in from the account ID."},
		PathStyle:   true,
	}
}

type quirks struct {
	s3kind.Default
}

func (quirks) RcloneProvider() string { return "Cloudflare" }

// LifecycleLimits leave out noncurrent actions and tag filters: R2 keeps no
// versions (rules with NoncurrentVersionExpiration or ExpiredObjectDeleteMarker
// are MalformedXML), and it accepts a Tag or ObjectSize filter but stores the
// rule without it, i.e. for the whole bucket (seen 2026-11).
func (q quirks) LifecycleLimits() s3kind.LifecycleLimits {
	l := q.Default.LifecycleLimits()
	l.MaxNewerVersions = 0
	l.TagFilters = false
	l.Noncurrent = false
	return l
}

var bucketNameRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// ValidateBucketName refuses dots, which R2 names do not take
// (InvalidBucketName).
func (q quirks) ValidateBucketName(name string) s3kind.BucketNameProblem {
	if p := q.Default.ValidateBucketName(name); p.Code != "" {
		return p
	}
	if !bucketNameRe.MatchString(name) {
		return s3kind.BucketNameProblem{Code: s3kind.BucketNameChars}
	}
	return s3kind.BucketNameProblem{}
}

func (quirks) ConditionalWrites() s3kind.ConditionalWrites {
	return s3kind.ConditionalWrites{Put: true, CompleteMultipart: true, CopyHeader: "cf-copy-destination-if-none-match"}
}

// AddressesWrittenVersions is false: R2 answers a PutObject with an
// x-amz-version-id although it has no versioning, and a HeadObject with any
// versionId (that one, "null") with 501 NotImplemented (seen 2026-11).
func (quirks) AddressesWrittenVersions() bool { return false }

// StoresEmptyWithoutCustomerKey: a zero-byte PutObject with SSE-C headers is
// answered without the key MD5 and stored plain (a HEAD or GET without a key
// reads it, a HEAD with the key is 400); objects with content are encrypted
// (seen 2026-11).
func (quirks) StoresEmptyWithoutCustomerKey() bool { return true }
