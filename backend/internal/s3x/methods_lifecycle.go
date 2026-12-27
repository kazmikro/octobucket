package s3x

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const (
	MethodGetLifecycle       = "bucket.getLifecycle"
	MethodPutLifecycle       = "bucket.putLifecycle"
	MethodDeleteLifecycle    = "bucket.deleteLifecycle"
	MethodCheckLifecycleRule = "bucket.checkLifecycleRule"
	MethodScheduleEmpty      = "bucket.scheduleEmpty"
	MethodCancelEmpty        = "bucket.cancelEmpty"
	MethodEmptyState         = "bucket.emptyState"
)

type lifecycleParams struct {
	bucketRef

	Rules    []LifecycleRule `json:"rules"`
	Revision string          `json:"revision"`
}

type ruleCheckParams struct {
	bucketRef

	Rule     LifecycleRule `json:"rule"`
	TagsText *string       `json:"tagsText,omitempty"`
}

var (
	_ rpc.Validator = (*lifecycleParams)(nil)
	_ rpc.Validator = (*ruleCheckParams)(nil)
)

type scheduledEmpty struct {
	Warnings []string `json:"warnings"`
	Expected string   `json:"expected,omitempty"`
}

func (r Runtime) lifecycleMethods() []source.Method {
	return []source.Method{
		method(MethodGetLifecycle, inBucket(r, r.getLifecycle)),
		needs(source.FeatureLifecycle, method(MethodPutLifecycle, inBucket(r, r.putLifecycle))),
		needs(source.FeatureLifecycle, method(MethodDeleteLifecycle, inBucket(r, r.deleteLifecycle))),
		needs(source.FeatureLifecycle, method(MethodCheckLifecycleRule, r.checkLifecycleRule)),
		blocksWrites(needs(source.FeatureLifecycle,
			method(MethodScheduleEmpty, inBucket(r, r.scheduleEmpty)))),
		needs(source.FeatureLifecycle, method(MethodCancelEmpty, inBucket(r, r.cancelEmpty))),
		method(MethodEmptyState, inBucket(r, r.emptyState)),
	}
}

func (Runtime) getLifecycle(ctx context.Context, c *s3.Client, p bucketRef) (Lifecycle, error) {
	return ReadLifecycle(ctx, c, p.Bucket)
}

func (r Runtime) putLifecycle(
	ctx context.Context, c *s3.Client, p lifecycleParams,
) (SavedLifecycle, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return SavedLifecycle{}, err
	}
	defer r.clients.forgetEmptying(p.ConnID, p.Bucket)
	return SaveLifecycle(ctx, c, q, p.Bucket, p.Revision, p.Rules)
}

type ruleCheckResult struct {
	check
	Tags map[string]string `json:"tags,omitempty"`
}

// checkLifecycleRule checks one rule of the editor; no request is made.
func (r Runtime) checkLifecycleRule(_ context.Context, p ruleCheckParams) (ruleCheckResult, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return ruleCheckResult{}, err
	}
	if p.TagsText != nil {
		p.Rule.Tags, err = parseRuleTags(*p.TagsText)
	}
	if err == nil {
		err = CheckRule(p.Rule, q.LifecycleLimits())
	}
	problem, err := checkOf(err)
	return ruleCheckResult{check: problem, Tags: p.Rule.Tags}, err
}

func (r Runtime) deleteLifecycle(ctx context.Context, c *s3.Client, p bucketRef) (rpc.Empty, error) {
	defer r.clients.forgetEmptying(p.ConnID, p.Bucket)
	return rpc.Empty{}, DeleteLifecycle(ctx, c, p.Bucket)
}

func (r Runtime) scheduleEmpty(ctx context.Context, c *s3.Client, p bucketRef) (scheduledEmpty, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return scheduledEmpty{}, err
	}
	now := time.Now()
	defer r.clients.forgetEmptying(p.ConnID, p.Bucket)
	w, err := ScheduleEmpty(ctx, c, q, p.Bucket, now)
	if err != nil {
		return scheduledEmpty{}, err
	}
	since := now.UTC().Format(time.DateOnly)
	return scheduledEmpty{Warnings: w, Expected: EmptyExpectedFor(ctx, c, p.Bucket, since)}, nil
}

func (r Runtime) cancelEmpty(ctx context.Context, c *s3.Client, p bucketRef) (rpc.Empty, error) {
	defer r.clients.forgetEmptying(p.ConnID, p.Bucket)
	return rpc.Empty{}, CancelEmpty(ctx, c, p.Bucket)
}

func (Runtime) emptyState(ctx context.Context, c *s3.Client, p bucketRef) (EmptyState, error) {
	return GetEmptyState(ctx, c, p.Bucket)
}
