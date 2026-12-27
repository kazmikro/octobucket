package s3kind

import (
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
)

// maxDeleteBatch is the DeleteObjects limit of S3.
const maxDeleteBatch = 1000

// Quirks are the hooks the core calls where providers differ.
type Quirks interface {
	ConditionalWrites() ConditionalWrites
	// IsWrittenETag reports whether head, the ETag a HEAD with the customer
	// key answers for an SSE-C object, names the object a write answered
	// with the ETag written.
	IsWrittenETag(head, written string) bool
	// AddressesWrittenVersions reports whether the version ID a write
	// answers with addresses that version in later requests (versionId).
	AddressesWrittenVersions() bool
	// StoresEmptyWithoutCustomerKey reports whether the provider keeps a
	// zero-byte object written with a customer key unencrypted.
	StoresEmptyWithoutCustomerKey() bool
	// ConfigureClient adjusts a client of the provider (retries, checksums, etc.).
	ConfigureClient(o *s3.Options)
	// ClassifyError turns an error only this provider produces into an rpc
	// error; nil when the error is not one of its own.
	ClassifyError(err error) *rpc.Error
	// DeleteChunk is the number of keys sent per DeleteObjects.
	DeleteChunk() int
	// ConditionalDelete reports whether DeleteObject atomically honors If-Match on unversioned objects.
	ConditionalDelete() bool
	// ConditionalPartCopy reports whether UploadPartCopy enforces the source ETag on every part.
	ConditionalPartCopy() bool
	// RegionalBuckets reports whether every bucket lives in a region of its
	// own, which requests must be signed for.
	RegionalBuckets() bool
	// PrepareCreateBucket adds what the provider needs to create a bucket in
	// the connection's region.
	PrepareCreateBucket(in *s3.CreateBucketInput, region string)
	// BucketNamespace names the set of buckets a connection to endpoint
	// addresses: two connections with the same namespace reach the same
	// buckets under the same names.
	BucketNamespace(endpoint string) string
	// RcloneProvider is rclone's name for the provider of its s3 backend.
	RcloneProvider() string
	// ARNPartition is the partition in the ARNs of a region.
	ARNPartition(region string) string
	// ReadBackDelays are the waits before reading a bucket configuration
	// again when the provider does not show a write at once.
	ReadBackDelays() []time.Duration
	// FreshBucket returns the window after a bucket is created in which the
	// provider may answer a request about it with "not found" although it
	// is there: a HEAD of an object in it with a 404 is asked again after
	// each of the retries delays, and "no such bucket" does not count as the
	// bucket being deleted within the window (nor for a bucket of unknown
	// age, where there is a window).
	FreshBucket() (window time.Duration, retries []time.Duration)
	// CustomerKeyPolicy reports whether a bucket policy can refuse uploads
	// without an SSE-C key, i.e. whether the provider evaluates the condition
	// key s3:x-amz-server-side-encryption-customer-algorithm.
	CustomerKeyPolicy() bool
	// PolicyDelay is how long a bucket policy change takes to apply.
	PolicyDelay() time.Duration
	// KeyPrincipals is how a bucket policy names an access key of the
	// provider; nil when its policies name no keys.
	KeyPrincipals() KeyPrincipals
	// LockLimits are the Object Lock modes and the longest retention.
	LockLimits() LockLimits
	// LifecycleLimits are the largest numbers a lifecycle rule takes and the
	// filters and actions the provider keeps.
	LifecycleLimits() LifecycleLimits
	// ValidateBucketName returns the problem with a name for a new bucket
	// (a code of BucketNameProblems with the values its text shows), no
	// code when the provider takes it.
	ValidateBucketName(name string) BucketNameProblem
	// VersioningLimits are what the provider lets a client do with bucket
	// versioning.
	VersioningLimits() VersioningLimits
}

// ConditionalWrites lists atomic destination preconditions. Some S3-compatible
// services accept a request while ignoring an unknown conditional header.
type ConditionalWrites struct {
	Put               bool
	CompleteMultipart bool
	// CopyHeader is the destination header for CopyObject. When absent,
	// servers with conditional multipart completion can publish a part copy.
	CopyHeader      string
	UnversionedOnly bool
}

type LockLimits struct {
	Modes    []string
	MaxDays  int32
	MaxYears int32
}

type LifecycleLimits struct {
	// MaxDays is the most days of any of a rule's actions.
	MaxDays int32
	// MaxNewerVersions is the most noncurrent versions a rule can keep.
	MaxNewerVersions int32
	// TagFilters reports whether a rule can select objects by tags. Checked
	// before saving: a server that drops the filter applies the rule to the
	// whole bucket.
	TagFilters bool
	// Noncurrent reports whether a rule can act on noncurrent versions and
	// delete markers.
	Noncurrent bool
	// AbortIncomplete reports whether a rule can abort incomplete multipart
	// uploads. Checked before saving: a server that ignores the action
	// stores the rule without it.
	AbortIncomplete bool
}

type VersioningLimits struct {
	// CanSuspend reports whether versioning can be suspended once enabled.
	CanSuspend bool
}

// Default is a plain S3-compatible server.
type Default struct{}

var _ Quirks = Default{}

func (Default) ConditionalWrites() ConditionalWrites { return ConditionalWrites{} }

func (Default) IsWrittenETag(head, written string) bool { return head == written }

func (Default) AddressesWrittenVersions() bool { return true }

func (Default) StoresEmptyWithoutCustomerKey() bool { return false }

// ConfigureClient sends checksums only where S3 requires them: many
// S3-compatible services reject the SDK's default integrity checksum headers.
func (Default) ConfigureClient(o *s3.Options) {
	o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
}

func (Default) ClassifyError(error) *rpc.Error { return nil }

func (Default) DeleteChunk() int { return maxDeleteBatch }

func (Default) ConditionalPartCopy() bool { return false }

func (Default) ConditionalDelete() bool { return false }

func (Default) RegionalBuckets() bool { return false }

func (Default) PrepareCreateBucket(*s3.CreateBucketInput, string) {}

// BucketNamespace is the endpoint's host and port: R2 endpoints, for one,
// include the account.
func (Default) BucketNamespace(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimRight(endpoint, "/"))
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port == "" || (u.Scheme == "https" && port == "443") ||
		(u.Scheme == "http" && port == "80") {
		return host
	}
	return host + ":" + port
}

func (Default) RcloneProvider() string { return "Other" }

// ARNPartition is "aws": S3-compatible services that understand policies
// take AWS ARNs.
func (Default) ARNPartition(string) string { return "aws" }

func (Default) ReadBackDelays() []time.Duration { return nil }

func (Default) FreshBucket() (time.Duration, []time.Duration) { return 0, nil }

// CustomerKeyPolicy is false unless confirmed for a provider: MinIO, for one,
// does not apply a bucket policy to signed requests at all.
func (Default) CustomerKeyPolicy() bool { return false }

func (Default) PolicyDelay() time.Duration { return 0 }

func (Default) KeyPrincipals() KeyPrincipals { return nil }

// LockLimits are those of the S3 API; the limits also guard against typos,
// since COMPLIANCE retention cannot be shortened by anyone.
func (Default) LockLimits() LockLimits {
	return LockLimits{
		Modes: []string{
			string(types.ObjectLockRetentionModeGovernance),
			string(types.ObjectLockRetentionModeCompliance),
		},
		MaxDays:  36500,
		MaxYears: 100,
	}
}

// LifecycleLimits allow all filters and actions and the 100 newer noncurrent
// versions S3 takes at most; the days are bounded only to catch typos
// (100 years).
func (Default) LifecycleLimits() LifecycleLimits {
	return LifecycleLimits{
		MaxDays: 36500, MaxNewerVersions: 100, TagFilters: true, Noncurrent: true,
		AbortIncomplete: true,
	}
}

// VersioningLimits allow suspending versioning, as S3 does.
func (Default) VersioningLimits() VersioningLimits { return VersioningLimits{CanSuspend: true} }

// ClassifiedError is an error a provider has recognized as one of its own.
// Clients of a provider wrap such errors, so that the provider decides how
// they reach the UI without the core knowing where an error came from.
type ClassifiedError struct {
	RPC *rpc.Error
	Err error
}

func (e *ClassifiedError) Error() string { return e.Err.Error() }

func (e *ClassifiedError) Unwrap() error { return e.Err }
