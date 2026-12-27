// Package hetzner is Hetzner Object Storage (Ceph RGW).
package hetzner

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

const ID = "hetzner"

type hetzner struct{}

func New() s3kind.Provider { return hetzner{} }

func (hetzner) ID() string { return ID }

func (hetzner) Kind() source.KindID { return s3kind.KindID }

func (hetzner) Matrix() []source.Feature {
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
		{ID: source.FeatureLifecycle, Status: source.StatusPartial,
			Reason: source.ReasonLifecycleRuleSubset},
		{ID: source.FeaturePolicies, Status: source.StatusPartial,
			Reason: source.ReasonPolicyConditionSubset},
		s3kind.KeyGrantsFeature(quirks{}),
		{ID: source.FeatureMultipartUploads, Status: source.StatusSupported},
		{ID: source.FeatureStorageClasses, Status: source.StatusUnsupported},
		{ID: source.FeatureSSEC, Status: source.StatusSupported},
	}
}

func (hetzner) Quirks() s3kind.Quirks { return quirks{} }

func (hetzner) Info() source.Info {
	return source.Info{
		Name:    source.Text{Key: "provider.hetzner.name", Text: "Hetzner Object Storage"},
		Hint:    source.Text{Key: "provider.hetzner.hint", Text: "fsn1, nbg1, hel1"},
		Badge:   "HZ",
		KeysURL: "https://docs.hetzner.com/storage/object-storage/getting-started/generating-s3-keys/",
	}
}

func (hetzner) Preset() s3kind.Preset {
	return s3kind.Preset{
		Regions: []s3kind.Region{
			{ID: "fsn1", Name: "Falkenstein"},
			{ID: "nbg1", Name: "Nuremberg"},
			{ID: "hel1", Name: "Helsinki"},
		},
		DefaultRegion:    "fsn1",
		EndpointTemplate: "https://{region}.your-objectstorage.com",
		PathStyle:        true,
	}
}

type quirks struct {
	s3kind.Default
}

func (q quirks) ConfigureClient(o *s3.Options) {
	q.Default.ConfigureClient(o)
	o.Retryer = retry.NewStandard(func(ro *retry.StandardOptions) {
		ro.Retryables = append(ro.Retryables, retry.IsErrorRetryableFunc(retryPhantomNoSuchBucket))
	})
}

// DeleteChunk is small because Hetzner deletes a few versions per second and
// cuts the answer to a DeleteObjects off after 60 s (the deletion still goes
// on), so a full batch of 1000 does not get answered.
func (quirks) DeleteChunk() int { return 100 }

// CustomerKeyPolicy is false: Hetzner does not fill in the condition key
// s3:x-amz-server-side-encryption-customer-algorithm, so a policy refusing
// uploads without it refuses every upload (seen on fsn1 once the policy had
// reached all nodes; before that, uploads with a key still passed).
func (quirks) CustomerKeyPolicy() bool { return false }

// PolicyDelay is 30 s: a policy change reached all nodes of fsn1 after about
// that long, both when set and when deleted.
func (quirks) PolicyDelay() time.Duration { return 30 * time.Second }

// FreshBucket covers the HEAD side of the phantom answers below: a HEAD has
// no body, so a node that does not know a fresh bucket yet answers a plain
// 404, the same as for a missing object. Seen on fsn1 for minutes after a
// bucket was created. The delays are short: a real 404 is common (an upload
// checks every new key), and only buckets this young pay for them.
func (quirks) FreshBucket() (time.Duration, []time.Duration) {
	return 10 * time.Minute, []time.Duration{300 * time.Millisecond, 700 * time.Millisecond}
}

func (quirks) KeyPrincipals() s3kind.KeyPrincipals { return keyPrincipals{} }

// keyPrincipals: Hetzner names a key of a project in a bucket policy as
// arn:aws:iam:::user/p<project id>:<access key>
// (docs.hetzner.com, Object Storage, S3 credentials). A key reaches every
// bucket of its own project anyway, so a grant matters for a key of another
// project.
type keyPrincipals struct{}

const (
	fieldProject   = "project"
	fieldAccessKey = "accessKey"
	principalHead  = "arn:aws:iam:::user/p"
)

var (
	projectID = regexp.MustCompile(`^[0-9]+$`)
	accessKey = regexp.MustCompile(`^[A-Z0-9]+$`)
)

func (keyPrincipals) Fields() []source.Field {
	return []source.Field{
		{
			ID: fieldProject, Type: source.FieldText, Required: true, Monospace: true,
			Label: source.Text{Key: "provider.hetzner.grant.project", Text: "Project ID"},
			PlaceholderText: &source.Text{Key: "provider.hetzner.grant.project.placeholder",
				Text: "The number in the project's address in Hetzner Console"},
		},
		{
			ID: fieldAccessKey, Type: source.FieldText, Required: true, Monospace: true,
			Label: source.Text{Key: "provider.hetzner.grant.accessKey", Text: "Access key"},
		},
	}
}

func (keyPrincipals) Principal(values map[string]string) (string, s3kind.KeyGrantProblem) {
	project := strings.TrimSpace(values[fieldProject])
	key := strings.TrimSpace(values[fieldAccessKey])
	for _, f := range []struct {
		id, value string
		format    *regexp.Regexp
	}{{fieldProject, project, projectID}, {fieldAccessKey, key, accessKey}} {
		switch {
		case f.value == "":
			return "", s3kind.KeyGrantProblem{Field: f.id, Code: s3kind.KeyGrantFieldRequired}
		case !f.format.MatchString(f.value):
			return "", s3kind.KeyGrantProblem{Field: f.id, Code: s3kind.KeyGrantFieldFormat}
		}
	}
	return principalHead + project + ":" + key, s3kind.KeyGrantProblem{}
}

func (keyPrincipals) Parse(principal string) (map[string]string, bool) {
	rest, ok := strings.CutPrefix(principal, principalHead)
	if !ok {
		return nil, false
	}
	project, key, ok := strings.Cut(rest, ":")
	if !ok || !projectID.MatchString(project) || !accessKey.MatchString(key) {
		return nil, false
	}
	return map[string]string{fieldProject: project, fieldAccessKey: key}, true
}

// retryPhantomNoSuchBucket retries the NoSuchBucket Hetzner answers for a
// bucket that exists: for minutes after a bucket is created, some of the
// nodes behind the endpoint do not know it yet (seen on fsn1 for about 6% of
// the requests to a bucket a few minutes old). Such an answer has no message
// (the SDK fills in "UnknownError"); a real one says "The specified bucket
// does not exist".
func retryPhantomNoSuchBucket(err error) aws.Ternary {
	var ae smithy.APIError
	if !errors.As(err, &ae) || ae.ErrorCode() != "NoSuchBucket" {
		return aws.UnknownTernary
	}
	if msg := ae.ErrorMessage(); msg == "" || msg == "UnknownError" {
		return aws.TrueTernary
	}
	return aws.UnknownTernary
}

func (quirks) ConditionalWrites() s3kind.ConditionalWrites {
	return s3kind.ConditionalWrites{Put: true, UnversionedOnly: true}
}
