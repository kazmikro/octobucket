package s3x

import (
	"context"
	"errors"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// The key grant methods change the text of the policy editor: no request is
// made, the policy is saved with bucket.putPolicy.
const (
	MethodKeyGrants      = "bucket.keyGrants"
	MethodCheckKeyGrant  = "bucket.checkKeyGrant"
	MethodAddKeyGrant    = "bucket.addKeyGrant"
	MethodRemoveKeyGrant = "bucket.removeKeyGrant"
)

type keyGrantParams struct {
	bucketRef

	Values map[string]string `json:"values"`
	Level  string            `json:"level"`
}

type addKeyGrantParams struct {
	keyGrantParams

	Policy string `json:"policy"`
}

type removeKeyGrantParams struct {
	bucketRef

	Policy    string `json:"policy"`
	Principal string `json:"principal"`
}

func (p removeKeyGrantParams) Validate() error {
	return firstErr(p.bucketRef.Validate(), required("principal", p.Principal))
}

// editedPolicy is the policy text after a change; "" when no statement is
// left.
type editedPolicy struct {
	Policy string `json:"policy"`
}

func (r Runtime) keyGrantMethods() []source.Method {
	return []source.Method{
		needs(source.FeatureKeyGrants, method(MethodKeyGrants, r.keyGrants)),
		needs(source.FeatureKeyGrants, method(MethodCheckKeyGrant, r.checkKeyGrant)),
		needs(source.FeatureKeyGrants, method(MethodAddKeyGrant, r.addKeyGrant)),
		needs(source.FeatureKeyGrants, method(MethodRemoveKeyGrant, r.removeKeyGrant)),
	}
}

var errNoKeyPrincipals = errors.New("the provider's bucket policies name no access keys")

// keyGrantScope is how the provider names keys and the ARN of the bucket.
func (r Runtime) keyGrantScope(ctx context.Context, p bucketRef) (s3kind.KeyPrincipals, string, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return nil, "", err
	}
	kp := q.KeyPrincipals()
	if kp == nil {
		return nil, "", errNoKeyPrincipals
	}
	region, err := r.clients.BucketRegion(ctx, p.ConnID, p.Bucket)
	if err != nil {
		return nil, "", err
	}
	return kp, BucketARN(q, p.Bucket, region), nil
}

func (r Runtime) keyGrants(ctx context.Context, p policyParams) (items[KeyGrant], error) {
	kp, arn, err := r.keyGrantScope(ctx, p.bucketRef)
	if err != nil {
		return items[KeyGrant]{}, err
	}
	return newItems(KeyGrants(p.Policy, arn, kp)), nil
}

func (r Runtime) checkKeyGrant(_ context.Context, p keyGrantParams) (check, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return check{}, err
	}
	kp := q.KeyPrincipals()
	if kp == nil {
		return check{}, errNoKeyPrincipals
	}
	_, err = CheckKeyGrant(kp, p.Values, p.Level)
	return checkOf(err)
}

func (r Runtime) addKeyGrant(ctx context.Context, p addKeyGrantParams) (editedPolicy, error) {
	kp, arn, err := r.keyGrantScope(ctx, p.bucketRef)
	if err != nil {
		return editedPolicy{}, err
	}
	principal, err := CheckKeyGrant(kp, p.Values, p.Level)
	if err != nil {
		return editedPolicy{}, err
	}
	policy, err := AddKeyGrant(p.Policy, arn, kp, principal, p.Level)
	return editedPolicy{Policy: policy}, err
}

func (r Runtime) removeKeyGrant(ctx context.Context, p removeKeyGrantParams) (editedPolicy, error) {
	kp, arn, err := r.keyGrantScope(ctx, p.bucketRef)
	if err != nil {
		return editedPolicy{}, err
	}
	policy, err := RemoveKeyGrant(p.Policy, arn, kp, p.Principal)
	return editedPolicy{Policy: policy}, err
}
