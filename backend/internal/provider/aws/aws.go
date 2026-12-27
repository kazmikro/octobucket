// Package aws is Amazon S3.
package aws

import (
	"errors"
	"regexp"
	"strings"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// DetailSSECBlocked marks an accessDenied that comes from the bucket's
// encryption settings refusing customer keys, not from permissions.
const DetailSSECBlocked = "sseCBlocked"

// DetailMissingNamespace marks a bucket name of an account's own namespace
// that AWS did not accept as such.
const DetailMissingNamespace = "MissingNamespaceHeader"

const ID = "aws"

// unconstrainedRegion is the region CreateBucket takes no LocationConstraint for.
const unconstrainedRegion = "us-east-1"

// sseCBlockedText is how AWS words the refusal; the code is a plain
// AccessDenied.
const sseCBlockedText = "blocked upload requests that specify Server Side Encryption with Customer provided keys"

// accountRegionalName matches bucket names in an account's own namespace:
// <prefix>-<12-digit account id>-<region>-an.
var accountRegionalName = regexp.MustCompile(`-\d{12}-[a-z0-9-]+-an$`)

type awsProvider struct{}

func New() s3kind.Provider { return awsProvider{} }

func (awsProvider) ID() string { return ID }

func (awsProvider) Kind() source.KindID { return s3kind.KindID }

// Problems are the codes only this provider sends, for the test that every
// code has a text in the clients.
func (awsProvider) Problems() []string { return []string{DetailSSECBlocked, DetailMissingNamespace} }

func (awsProvider) Matrix() []source.Feature {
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
		{ID: source.FeatureStorageClasses, Status: source.StatusSupported},
		// New buckets block SSE-C in their encryption settings since 2026.
		{ID: source.FeatureSSEC, Status: source.StatusPartial,
			Reason: source.ReasonSSECBlockedByDefault},
	}
}

func (awsProvider) Quirks() s3kind.Quirks { return quirks{} }

func (awsProvider) Info() source.Info {
	return source.Info{
		Name:    source.Text{Key: "provider.aws.name", Text: "Amazon S3"},
		Hint:    source.Text{Key: "provider.aws.hint", Text: "All AWS regions"},
		Badge:   "S3",
		KeysURL: "https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_access-keys.html",
	}
}

func (awsProvider) Preset() s3kind.Preset {
	return s3kind.Preset{
		Regions: []s3kind.Region{
			{ID: "us-east-1", Name: "US East (N. Virginia)"},
			{ID: "us-east-2", Name: "US East (Ohio)"},
			{ID: "us-west-1", Name: "US West (N. California)"},
			{ID: "us-west-2", Name: "US West (Oregon)"},
			{ID: "ca-central-1", Name: "Canada (Central)"},
			{ID: "eu-central-1", Name: "Europe (Frankfurt)"},
			{ID: "eu-central-2", Name: "Europe (Zurich)"},
			{ID: "eu-west-1", Name: "Europe (Ireland)"},
			{ID: "eu-west-2", Name: "Europe (London)"},
			{ID: "eu-west-3", Name: "Europe (Paris)"},
			{ID: "eu-north-1", Name: "Europe (Stockholm)"},
			{ID: "eu-south-1", Name: "Europe (Milan)"},
			{ID: "ap-northeast-1", Name: "Asia Pacific (Tokyo)"},
			{ID: "ap-northeast-2", Name: "Asia Pacific (Seoul)"},
			{ID: "ap-southeast-1", Name: "Asia Pacific (Singapore)"},
			{ID: "ap-southeast-2", Name: "Asia Pacific (Sydney)"},
			{ID: "ap-south-1", Name: "Asia Pacific (Mumbai)"},
			{ID: "sa-east-1", Name: "South America (São Paulo)"},
			{ID: "eusc-de-east-1", Name: "AWS European Sovereign Cloud (Germany)"},
			{ID: "cn-north-1", Name: "China (Beijing)"},
			{ID: "cn-northwest-1", Name: "China (Ningxia)"},
			{ID: "us-gov-west-1", Name: "AWS GovCloud (US-West)"},
			{ID: "us-gov-east-1", Name: "AWS GovCloud (US-East)"},
		},
		DefaultRegion: "eu-central-1",
	}
}

type quirks struct {
	s3kind.Default
}

// ConfigureClient keeps the SDK defaults, checksums included.
func (quirks) ConfigureClient(*s3.Options) {}

func (quirks) RegionalBuckets() bool { return true }

// BucketNamespace is the same for every endpoint: bucket names are unique
// across all of S3.
func (quirks) BucketNamespace(string) string { return ID }

func (quirks) RcloneProvider() string { return "AWS" }

// ClassifyError recognizes the refusal of new buckets, which since 2026 block
// SSE-C in their default encryption settings (BlockedEncryptionTypes).
func (quirks) ClassifyError(err error) *rpc.Error {
	var ae smithy.APIError
	if !errors.As(err, &ae) {
		return nil
	}
	if ae.ErrorCode() == "AccessDenied" && strings.Contains(ae.ErrorMessage(), sseCBlockedText) {
		e := rpc.Errorf(rpc.KindAccessDenied,
			"the bucket refuses SSE-C: its encryption settings block customer keys")
		e.Data.Detail = DetailSSECBlocked
		return e
	}
	if ae.ErrorCode() == "MissingNamespaceHeader" {
		e := rpc.Errorf(rpc.KindValidation,
			"names ending in -<account id>-<region>-an belong to an account's own namespace: %s",
			ae.ErrorMessage())
		e.Data.Detail = DetailMissingNamespace
		return e
	}
	return nil
}

// PrepareCreateBucket names the region, and creates a bucket named for an
// account's own namespace there; AWS refuses such a name without the
// namespace header.
func (quirks) PrepareCreateBucket(in *s3.CreateBucketInput, region string) {
	if region != "" && region != unconstrainedRegion {
		in.CreateBucketConfiguration = &types.CreateBucketConfiguration{
			LocationConstraint: types.BucketLocationConstraint(region),
		}
	}
	if accountRegionalName.MatchString(sdkaws.ToString(in.Bucket)) {
		in.BucketNamespace = types.BucketNamespaceAccountRegional
	}
}

// ARNPartition tells the partition by the region: AWS keeps separate
// partitions, with ARNs of their own, for China, GovCloud and the European
// Sovereign Cloud.
func (quirks) ARNPartition(region string) string {
	switch {
	case strings.HasPrefix(region, "cn-"):
		return "aws-cn"
	case strings.HasPrefix(region, "us-gov-"):
		return "aws-us-gov"
	case strings.HasPrefix(region, "eusc-"):
		return "aws-eusc"
	}
	return "aws"
}

// ReadBackDelays wait for AWS, which answers with the old lifecycle
// configuration for a while after a write (seen on eusc-de-east-1), so the
// rules just saved look dropped when read back at once.
func (quirks) ReadBackDelays() []time.Duration {
	return []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
}

// Prefixes and suffixes AWS keeps for its own kinds of buckets and aliases.
var (
	reservedPrefixes = []string{"xn--", "sthree-", "amzn-s3-demo-"}
	reservedSuffixes = []string{"-s3alias", "--ol-s3", ".mrap", "--x-s3", "--table-s3"}
)

func (q quirks) ValidateBucketName(name string) s3kind.BucketNameProblem {
	if p := q.Default.ValidateBucketName(name); p.Code != "" {
		return p
	}
	for _, r := range reservedPrefixes {
		if strings.HasPrefix(name, r) {
			return s3kind.BucketNameProblem{Code: s3kind.BucketNameReserved}
		}
	}
	for _, r := range reservedSuffixes {
		if strings.HasSuffix(name, r) {
			return s3kind.BucketNameProblem{Code: s3kind.BucketNameReserved}
		}
	}
	return s3kind.BucketNameProblem{}
}

// CustomerKeyPolicy is true as confirmed on eusc-de-east-1 (TestRealSSEC).
func (quirks) CustomerKeyPolicy() bool { return true }

func (quirks) ConditionalDelete() bool { return true }

func (quirks) ConditionalWrites() s3kind.ConditionalWrites {
	return s3kind.ConditionalWrites{Put: true, CompleteMultipart: true, CopyHeader: "If-None-Match"}
}

func (quirks) ConditionalPartCopy() bool { return true }
