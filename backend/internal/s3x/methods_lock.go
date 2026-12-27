package s3x

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const (
	MethodGetObjectLock        = "bucket.getObjectLock"
	MethodSetObjectLockDefault = "bucket.setObjectLockDefault"
	MethodCheckLockDefault     = "bucket.checkObjectLockDefault"
	MethodGetRetention         = "object.getRetention"
	MethodCheckRetention       = "object.checkRetention"
	MethodPutRetention         = "object.putRetention"
	MethodSetLegalHold         = "object.setLegalHold"
	MethodDeleteVersionBypass  = "object.deleteVersionBypass"
)

type lockDefaultParams struct {
	bucketRef

	Mode  string `json:"mode"`
	Days  int32  `json:"days"`
	Years int32  `json:"years"`
}

// retentionParams is a change of a version's retention: a mode with one
// period (days, hours or years from now by the backend's clock, or the
// date retainUntil), or no mode to remove it.
type retentionParams struct {
	objectRef
	RetentionPeriod

	Mode   string `json:"mode"`
	Bypass bool   `json:"bypassGovernance"`
	// Confirmation is the one object.checkRetention gave, sent back with
	// object.putRetention.
	Confirmation *RetentionConfirmation `json:"confirmation,omitempty"`
}

func (p retentionParams) change() RetentionChange {
	return RetentionChange{
		Mode: p.Mode, Period: p.RetentionPeriod, BypassGovernance: p.Bypass,
		Confirmation: p.Confirmation,
	}
}

type legalHoldParams struct {
	objectRef

	On bool `json:"on"`
}

var (
	_ rpc.Validator = (*legalHoldParams)(nil)
	_ rpc.Validator = (*lockDefaultParams)(nil)
	_ rpc.Validator = (*retentionParams)(nil)
)

func (r Runtime) lockMethods() []source.Method {
	return []source.Method{
		method(MethodGetObjectLock, inBucket(r, r.getObjectLock)),
		needs(source.FeatureObjectLock, method(MethodCheckLockDefault, r.checkObjectLockDefault)),
		needs(source.FeatureObjectLock, method(MethodSetObjectLockDefault, inBucket(r, r.setObjectLockDefault))),
		method(MethodGetRetention, inBucket(r, r.getRetention)),
		needs(source.FeatureObjectLock, method(MethodCheckRetention, inBucket(r, r.checkRetention))),
		needs(source.FeatureObjectLock, method(MethodPutRetention, inBucket(r, r.putRetention))),
		needs(source.FeatureObjectLock, method(MethodSetLegalHold, inBucket(r, r.setLegalHold))),
		deletes(needs(source.FeatureObjectLock,
			method(MethodDeleteVersionBypass, inBucket(r, r.deleteVersionBypass)))),
	}
}

func (Runtime) getObjectLock(ctx context.Context, c *s3.Client, p bucketRef) (LockConfig, error) {
	return GetLockConfig(ctx, c, p.Bucket)
}

// lockDefaultCheck is the answer of bucket.checkObjectLockDefault: the plan,
// or the problem bucket.setObjectLockDefault would refuse with.
type lockDefaultCheck struct {
	DefaultPlan
	check
}

// retentionCheck is the answer of object.checkRetention.
type retentionCheck struct {
	RetentionPlan
	check
}

// checkObjectLockDefault judges a default retention as setObjectLockDefault
// does; no request is made.
func (r Runtime) checkObjectLockDefault(
	_ context.Context, p lockDefaultParams,
) (lockDefaultCheck, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return lockDefaultCheck{}, err
	}
	lc := LockConfig{Mode: p.Mode, Days: p.Days, Years: p.Years}
	plan, err := PlanLockDefault(lc, q.LockLimits(), time.Now())
	c, err := checkOf(err)
	return lockDefaultCheck{DefaultPlan: plan, check: c}, err
}

func (r Runtime) setObjectLockDefault(
	ctx context.Context, c *s3.Client, p lockDefaultParams,
) (rpc.Empty, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return rpc.Empty{}, err
	}
	lc := LockConfig{Mode: p.Mode, Days: p.Days, Years: p.Years}
	return rpc.Empty{}, SetLockDefault(ctx, c, p.Bucket, lc, q.LockLimits())
}

func (Runtime) getRetention(ctx context.Context, c *s3.Client, p objectRef) (Retention, error) {
	r, err := GetRetention(ctx, c, p.Bucket, p.Key, p.VersionID)
	if err != nil {
		return r, err
	}
	r.DeleteBlocked = r.deleteBlocked(time.Now())
	return r, nil
}

// checkRetention reads the retention of the version (one request) and
// judges the change as putRetention does.
func (r Runtime) checkRetention(
	ctx context.Context, c *s3.Client, p retentionParams,
) (retentionCheck, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return retentionCheck{}, err
	}
	plan, err := CheckRetention(ctx, c, p.Bucket, p.Key, p.VersionID, p.change(), q.LockLimits())
	ck, err := checkOfLocked(err)
	return retentionCheck{RetentionPlan: plan, check: ck}, err
}

func (r Runtime) putRetention(ctx context.Context, c *s3.Client, p retentionParams) (rpc.Empty, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return rpc.Empty{}, err
	}
	return rpc.Empty{}, PutRetention(ctx, c, p.Bucket, p.Key, p.VersionID, p.change(), q.LockLimits())
}

func (Runtime) setLegalHold(ctx context.Context, c *s3.Client, p legalHoldParams) (rpc.Empty, error) {
	return rpc.Empty{}, SetLegalHold(ctx, c, p.Bucket, p.Key, p.VersionID, p.On)
}

func (Runtime) deleteVersionBypass(ctx context.Context, c *s3.Client, p versionParams) (rpc.Empty, error) {
	return rpc.Empty{}, DeleteVersionBypass(ctx, c, p.Bucket, p.Key, p.VersionID)
}
