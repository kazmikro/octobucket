package s3x

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const (
	MethodListUploads      = "bucket.listUploads"
	MethodPlanAbortUploads = "bucket.planAbortUploads"
	MethodAbortUploads     = "bucket.abortUploads"
)

type abortParams struct {
	bucketRef

	Uploads       []UploadRef `json:"uploads,omitempty"`
	OlderThanDays int         `json:"olderThanDays,omitempty"`
}

// abortUploadsParams carry the plan bucket.planAbortUploads gave for the
// same filter: only that set of uploads is aborted.
type abortUploadsParams struct {
	abortParams

	Plan string `json:"plan"`
}

func (p abortParams) Validate() error {
	if err := p.bucketRef.Validate(); err != nil {
		return err
	}
	if len(p.Uploads) == 0 && p.OlderThanDays <= 0 {
		return rpc.InvalidParamsf("give uploads or olderThanDays")
	}
	if p.OlderThanDays > MaxAbortUploadsDays {
		return rpc.InvalidParamsf("olderThanDays must be at most %d", MaxAbortUploadsDays)
	}
	return nil
}

var _ rpc.Validator = (*abortParams)(nil)

func (r Runtime) uploadMethods() []source.Method {
	return []source.Method{
		method(MethodListUploads, inBucket(r, r.listUploads)),
		needs(source.FeatureMultipartUploads, method(MethodPlanAbortUploads, inBucket(r, r.planAbortUploads))),
		deletes(needs(source.FeatureMultipartUploads,
			method(MethodAbortUploads, inBucket(r, r.abortUploads)))),
	}
}

func (Runtime) listUploads(ctx context.Context, c *s3.Client, p bucketRef) (items[Upload], error) {
	u, err := ListUploads(ctx, c, p.Bucket)
	return newItems(u), err
}

func (p abortParams) before() time.Time {
	if len(p.Uploads) > 0 {
		return time.Time{}
	}
	return time.Now().AddDate(0, 0, -p.OlderThanDays)
}

func (Runtime) planAbortUploads(ctx context.Context, c *s3.Client, p abortParams) (AbortPlan, error) {
	return PlanAbortUploads(ctx, c, p.Bucket, p.Uploads, p.before())
}

func (Runtime) abortUploads(ctx context.Context, c *s3.Client, p abortUploadsParams) (AbortResult, error) {
	return AbortUploads(ctx, c, p.Bucket, p.Uploads, p.before(), p.Plan)
}
