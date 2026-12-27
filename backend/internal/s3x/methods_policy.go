package s3x

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const (
	MethodGetPolicy       = "bucket.getPolicy"
	MethodPutPolicy       = "bucket.putPolicy"
	MethodCheckPolicy     = "bucket.checkPolicy"
	MethodPolicyTemplates = "bucket.policyTemplates"
	MethodDeletePolicy    = "bucket.deletePolicy"
)

type policyParams struct {
	bucketRef

	Policy string `json:"policy"`
}

// putPolicyParams reject a malformed policy before the connection is looked
// at: as the parameters do, before a connection of another kind is refused.
type putPolicyParams struct {
	policyParams

	Revision string `json:"revision"`
	// ConfirmRisks is the confirmation bucket.checkPolicy gave for this
	// policy: a policy with risks (PolicyRisks) is refused without it.
	ConfirmRisks string `json:"confirmRisks,omitempty"`
}

type deletePolicyParams struct {
	bucketRef

	Revision string `json:"revision"`
}

func (p putPolicyParams) Validate() error {
	return firstErr(p.policyParams.Validate(), CheckPolicy(p.Policy))
}

var (
	_ rpc.Validator = (*policyParams)(nil)
	_ rpc.Validator = (*putPolicyParams)(nil)
	_ rpc.Validator = (*deletePolicyParams)(nil)
)

type policyInfo struct {
	Policy string `json:"policy"`
	// Revision names the stored policy; putPolicy and deletePolicy change
	// only that one.
	Revision string `json:"revision"`
}

// policyCheck is a check of the syntax and, for a policy without problems,
// what saving it needs confirmed.
type policyCheck struct {
	check
	PolicyRiskCheck
}

type policyRevisionInfo struct {
	Revision string `json:"revision"`
}

func (r Runtime) policyMethods() []source.Method {
	return []source.Method{
		method(MethodGetPolicy, inBucket(r, r.getPolicy)),
		needs(source.FeaturePolicies, method(MethodPutPolicy, inBucket(r, r.putPolicy))),
		needs(source.FeaturePolicies, method(MethodCheckPolicy, r.checkPolicy)),
		needs(source.FeaturePolicies, method(MethodPolicyTemplates, r.policyTemplates)),
		needs(source.FeaturePolicies, method(MethodDeletePolicy, inBucket(r, r.deletePolicy))),
	}
}

func (Runtime) getPolicy(ctx context.Context, c *s3.Client, p bucketRef) (policyInfo, error) {
	pol, err := GetPolicy(ctx, c, p.Bucket)
	if err != nil {
		return policyInfo{}, err
	}
	return policyInfo{Policy: pol, Revision: policyRevision(pol)}, nil
}

func (Runtime) putPolicy(
	ctx context.Context, c *s3.Client, p putPolicyParams,
) (policyRevisionInfo, error) {
	if err := CheckPolicyRisks(p.Policy, p.Bucket, p.ConfirmRisks); err != nil {
		return policyRevisionInfo{}, err
	}
	rev, err := PutPolicy(ctx, c, p.Bucket, p.Revision, p.Policy)
	return policyRevisionInfo{Revision: rev}, err
}

// checkPolicy applies the checks of putPolicy; no request is made.
func (r Runtime) checkPolicy(_ context.Context, p policyParams) (policyCheck, error) {
	if _, err := r.clients.Quirks(p.ConnID); err != nil {
		return policyCheck{}, err
	}
	c, err := checkOf(CheckPolicy(p.Policy))
	if err != nil || c.Reason != "" {
		return policyCheck{check: c}, err
	}
	return policyCheck{PolicyRiskCheck: PolicyRisks(p.Policy, p.Bucket)}, nil
}

func (r Runtime) policyTemplates(ctx context.Context, p bucketRef) (items[PolicyTemplate], error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return items[PolicyTemplate]{}, err
	}
	region, err := r.clients.BucketRegion(ctx, p.ConnID, p.Bucket)
	if err != nil {
		return items[PolicyTemplate]{}, err
	}
	list, err := PolicyTemplates(q, BucketARN(q, p.Bucket, region))
	return newItems(list), err
}

func (Runtime) deletePolicy(
	ctx context.Context, c *s3.Client, p deletePolicyParams,
) (policyRevisionInfo, error) {
	rev, err := DeletePolicy(ctx, c, p.Bucket, p.Revision)
	return policyRevisionInfo{Revision: rev}, err
}
