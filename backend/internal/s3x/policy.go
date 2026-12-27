package s3x

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// GetPolicy returns the policy JSON ("" when there is none).
func GetPolicy(ctx context.Context, c *s3.Client, bucket string) (string, error) {
	out, err := c.GetBucketPolicy(ctx, &s3.GetBucketPolicyInput{Bucket: aws.String(bucket)})
	if isCode(err, "NoSuchBucketPolicy") {
		return "", nil
	}
	if err != nil {
		return "", MapError(err)
	}
	return aws.ToString(out.Policy), nil
}

// BucketARN is the ARN of a bucket in policies.
func BucketARN(q s3kind.Quirks, bucket, region string) string {
	return "arn:" + q.ARNPartition(region) + ":s3:::" + bucket
}

// Problems of a bucket policy: the detail of a validation error and the
// reason of bucket.checkPolicy.
const (
	PolicyEmpty          = "policyEmpty"
	PolicyJSONSyntax     = "policyJsonSyntax"
	PolicyNotObject      = "policyNotObject"
	PolicyTrailingData   = "policyTrailingData"
	PolicyNoStatement    = "policyNoStatement"
	PolicyStatementEmpty = "policyStatementEmpty"
	PolicyStatementType  = "policyStatementType"
	PolicyRejected       = "policyRejected"
)

func PolicyProblems() []string {
	return []string{
		PolicyEmpty, PolicyJSONSyntax, PolicyNotObject, PolicyTrailingData, PolicyNoStatement,
		PolicyStatementEmpty, PolicyStatementType, PolicyRejected,
	}
}

const policyField = "policy"

// CheckPolicy is the check bucket.checkPolicy answers with and bucket.putPolicy
// applies before sending: syntax and the shape every server needs.
func CheckPolicy(policy string) error {
	if strings.TrimSpace(policy) == "" {
		return rpc.Problemf(policyField, PolicyEmpty, "the policy is empty")
	}
	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(policy))
	if err := dec.Decode(&doc); err != nil {
		var se *json.SyntaxError
		if errors.As(err, &se) {
			line := strings.Count(policy[:min(int(se.Offset), len(policy))], "\n") + 1
			return rpc.Problemf(policyField, PolicyJSONSyntax, "invalid JSON at line %d: %v", line, se).
				WithParams(map[string]any{"line": line})
		}
		return rpc.Problemf(policyField, PolicyNotObject, "the policy is not a JSON object: %v", err)
	}
	if dec.More() {
		return rpc.Problemf(policyField, PolicyTrailingData, "trailing data after the policy document")
	}
	st, ok := doc["Statement"]
	if !ok {
		return rpc.Problemf(policyField, PolicyNoStatement, `the policy needs a "Statement"`)
	}
	switch v := st.(type) {
	case []any:
		if len(v) == 0 {
			return rpc.Problemf(policyField, PolicyStatementEmpty, `"Statement" must not be empty`)
		}
	case map[string]any:
	default:
		return rpc.Problemf(policyField, PolicyStatementType, `"Statement" must be an object or a list`)
	}
	return nil
}

// PutPolicy stores the policy over the stored one of revision base and
// returns the revision of the policy as read back ("" when it could not be
// read).
func PutPolicy(ctx context.Context, c *s3.Client, bucket, base, policy string) (string, error) {
	if err := CheckPolicy(policy); err != nil {
		return "", err
	}
	if err := checkPolicyBase(ctx, c, bucket, base); err != nil {
		return "", err
	}
	if err := putPolicy(ctx, c, bucket, policy); err != nil {
		return "", err
	}
	back, err := GetPolicy(ctx, c, bucket)
	if err != nil {
		return "", nil // stored; the client loads it again
	}
	return policyRevision(back), nil
}

// DeletePolicy removes the stored policy of revision base and returns the
// revision of no policy.
func DeletePolicy(ctx context.Context, c *s3.Client, bucket, base string) (string, error) {
	if err := checkPolicyBase(ctx, c, bucket, base); err != nil {
		return "", err
	}
	_, err := c.DeleteBucketPolicy(ctx, &s3.DeleteBucketPolicyInput{Bucket: aws.String(bucket)})
	if err != nil && !isCode(err, "NoSuchBucketPolicy") {
		return "", MapError(err)
	}
	return policyRevision(""), nil
}

func checkPolicyBase(ctx context.Context, c *s3.Client, bucket, base string) error {
	cur, err := GetPolicy(ctx, c, bucket)
	if err != nil {
		return err
	}
	return checkRevision(base, policyRevision(cur), PolicyChanged, "bucket policy")
}

func putPolicy(ctx context.Context, c *s3.Client, bucket, policy string) error {
	_, err := c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{
		Bucket: aws.String(bucket),
		Policy: aws.String(policy),
	})
	// RustFS refuses a policy it cannot parse with InvalidArgument; on
	// PutBucketPolicy the argument can only be the policy.
	if isCode(err, "MalformedPolicy", "InvalidPolicyDocument", "InvalidArgument") {
		var re *rpc.Error
		if errors.As(MapError(err), &re) {
			return rpc.Problemf(policyField, PolicyRejected, "the server rejected the policy: %s", re.Message).
				WithParams(map[string]any{"message": re.Message})
		}
	}
	return MapError(err)
}
