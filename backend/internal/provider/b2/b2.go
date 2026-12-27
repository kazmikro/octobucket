// Package b2 is Backblaze B2.
package b2

import (
	"errors"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/ratelimit"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

const ID = "b2"

// DetailKeyNotForS3 marks the refusal of a key ID the S3 API does not take,
// such as that of the master application key.
const DetailKeyNotForS3 = "keyNotForS3"

// DetailCapExceeded marks a request refused because a daily cap of the
// account (download bandwidth, Class B or Class C transactions) is reached.
const DetailCapExceeded = "capExceeded"

// capExceededText is in the message of such a refusal, a plain AccessDenied:
// "Cannot download file, download bandwidth or transaction (Class B) cap
// exceeded. See the Caps & Alerts page to increase your cap." A HEAD gets a
// 403 without a body, which cannot be told from a denied permission.
const capExceededText = "cap exceeded"

// malformedKeyText is how B2 words the refusal of a key ID that is not of an
// application key; the code, InvalidAccessKeyId, is that of any unknown key.
const malformedKeyText = "Malformed Access Key Id"

// Bucket names: B2 takes 6 to 63 characters and keeps the prefix "b2-".
const (
	minBucketName  = 6
	reservedPrefix = "b2-"
)

// B2 answers 503 ServiceUnavailable when a server of a vault is busy and asks
// clients to try again later. On eu-central-003 such answers came in bursts
// that refused every request for well over 20 s, so a request is tried more
// often and waits longer than with the SDK's default (3 attempts, waits of
// milliseconds for an error it does not count as throttling).
const (
	maxAttempts = 10
	minBackoff  = time.Second
	maxBackoff  = 30 * time.Second
)

type b2 struct{}

func New() s3kind.Provider { return b2{} }

func (b2) ID() string { return ID }

func (b2) Kind() source.KindID { return s3kind.KindID }

func (b2) Matrix() []source.Feature {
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
		{ID: source.FeatureVersioning, Status: source.StatusPartial,
			Reason: source.ReasonVersioningAlwaysOn},
		{ID: source.FeatureDeleteMarkers, Status: source.StatusSupported,
			Reason: source.ReasonHideMarkers},
		{ID: source.FeatureObjectLock, Status: source.StatusSupported},
		{ID: source.FeatureLifecycle, Status: source.StatusUnsupported,
			Reason: source.ReasonLifecycleOutsideS3API},
		{ID: source.FeaturePolicies, Status: source.StatusUnsupported},
		s3kind.KeyGrantsFeature(quirks{}),
		{ID: source.FeatureMultipartUploads, Status: source.StatusSupported},
		{ID: source.FeatureStorageClasses, Status: source.StatusUnsupported},
		{ID: source.FeatureSSEC, Status: source.StatusSupported},
	}
}

func (b2) Quirks() s3kind.Quirks { return quirks{} }

func (b2) Problems() []string { return []string{DetailKeyNotForS3, DetailCapExceeded} }

func (b2) Info() source.Info {
	return source.Info{
		Name:    source.Text{Key: "provider.b2.name", Text: "Backblaze B2"},
		Hint:    source.Text{Key: "provider.b2.hint", Text: "S3-compatible API"},
		Badge:   "B2",
		KeysURL: "https://www.backblaze.com/docs/cloud-storage-create-and-manage-app-keys",
	}
}

func (b2) Preset() s3kind.Preset {
	return s3kind.Preset{
		Regions: []s3kind.Region{
			{ID: "us-west-000", Name: "US West (000)"},
			{ID: "us-west-001", Name: "US West (001)"},
			{ID: "us-west-002", Name: "US West (002)"},
			{ID: "us-west-004", Name: "US West (004)"},
			{ID: "us-east-005", Name: "US East (005)"},
			{ID: "eu-central-003", Name: "EU Central (003)"},
			{ID: "ca-east-006", Name: "Canada East (006)"},
		},
		DefaultRegion:    "us-west-004",
		EndpointTemplate: "https://s3.{region}.backblazeb2.com",
		PathStyle:        true,
	}
}

type quirks struct {
	s3kind.Default
}

// VersioningLimits: versioning of a B2 bucket is always on.
func (quirks) VersioningLimits() s3kind.VersioningLimits {
	return s3kind.VersioningLimits{CanSuspend: false}
}

func (q quirks) ConfigureClient(o *s3.Options) {
	q.Default.ConfigureClient(o)
	o.Retryer = retry.NewStandard(func(ro *retry.StandardOptions) {
		ro.MaxAttempts = maxAttempts
		ro.Backoff = busyBackoff{}
		// The SDK's retry quota is shared by all requests of the client: a
		// burst of 503s on the parts of one upload used it up, and requests
		// then failed at their first 503.
		ro.RateLimiter = ratelimit.None
	})
}

func (quirks) ClassifyError(err error) *rpc.Error {
	var ae smithy.APIError
	if !errors.As(err, &ae) {
		return nil
	}
	switch {
	case ae.ErrorCode() == "InvalidAccessKeyId" &&
		strings.Contains(ae.ErrorMessage(), malformedKeyText):
		e := rpc.Errorf(rpc.KindAuth,
			"the key ID is not of an application key the S3 API takes; the master key does not work")
		e.Data.Detail = DetailKeyNotForS3
		return e
	case ae.ErrorCode() == "AccessDenied" && strings.Contains(ae.ErrorMessage(), capExceededText):
		e := rpc.Errorf(rpc.KindAccessDenied, "%s", ae.ErrorMessage())
		e.Data.Detail = DetailCapExceeded
		return e
	}
	return nil
}

// ConditionalPartCopy is true: UploadPartCopy refuses a part whose source no
// longer has the ETag of x-amz-copy-source-if-match (eu-central-003).
func (quirks) ConditionalPartCopy() bool { return true }

func (q quirks) ValidateBucketName(name string) s3kind.BucketNameProblem {
	if len(name) < minBucketName {
		return s3kind.BucketNameProblem{
			Code:   s3kind.BucketNameLength,
			Params: map[string]any{"min": minBucketName, "max": s3kind.MaxBucketName},
		}
	}
	if p := q.Default.ValidateBucketName(name); p.Code != "" {
		return p
	}
	if strings.HasPrefix(name, reservedPrefix) {
		return s3kind.BucketNameProblem{Code: s3kind.BucketNameReserved}
	}
	return s3kind.BucketNameProblem{}
}

// busyBackoff waits from half to all of minBackoff doubled per attempt, at
// most maxBackoff: about two minutes over all attempts.
type busyBackoff struct{}

func (busyBackoff) BackoffDelay(attempt int, _ error) (time.Duration, error) {
	d := maxBackoff
	if attempt < 6 {
		d = min(maxBackoff, minBackoff<<max(attempt-1, 0))
	}
	return d/2 + rand.N(d/2+1), nil
}
