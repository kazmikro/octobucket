package s3x

import (
	"context"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

func (cl *Clients) Quirks(connID string) (s3kind.Quirks, error) {
	c, err := cl.lookup(connID)
	if err != nil {
		return nil, err
	}
	return c.provider.Quirks(), nil
}

// EmptiesByRules reports whether the provider of a connection can empty a
// bucket by lifecycle rules (bucket.scheduleEmpty): the lifecycle feature of
// its matrix is not unsupported and its emptyByRules param is not false.
func (cl *Clients) EmptiesByRules(connID string) (bool, error) {
	c, err := cl.lookup(connID)
	if err != nil {
		return false, err
	}
	matrix, ok := cl.providers.Matrix(c.provider.ID())
	if !ok {
		return false, nil
	}
	for _, f := range s3kind.WithParams(matrix, c.provider.Quirks(), "") {
		if f.ID == source.FeatureLifecycle {
			byRules, _ := f.Params[source.ParamEmptyByRules].(bool)
			return f.Status != source.StatusUnsupported && byRules, nil
		}
	}
	return false, nil
}

// classifyErrors lets the provider recognize the errors of its own. It runs
// in the initialize step, around the retries, so it sees the final error.
func classifyErrors(q s3kind.Quirks) func(*middleware.Stack) error {
	classify := middleware.InitializeMiddlewareFunc("ClassifyProviderError", func(
		ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler,
	) (middleware.InitializeOutput, middleware.Metadata, error) {
		out, md, err := next.HandleInitialize(ctx, in)
		if err != nil {
			if e := q.ClassifyError(err); e != nil {
				err = &s3kind.ClassifiedError{RPC: e, Err: err}
			}
		}
		return out, md, err
	})
	return func(stack *middleware.Stack) error {
		return stack.Initialize.Add(classify, middleware.Before)
	}
}

// retryFreshBucketHead asks a HEAD of an object again when it gets a 404 in
// a bucket young enough for the provider's FreshBucket window. A bucket of
// unknown age is not retried: a real 404 is the common answer. It runs in
// the initialize step, so every attempt is a full operation with its own
// request and retries.
func retryFreshBucketHead(
	q s3kind.Quirks, age BucketAgeFunc,
) func(*middleware.Stack) error {
	window, delays := q.FreshBucket()
	retry := middleware.InitializeMiddlewareFunc("RetryFreshBucketHead", func(
		ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler,
	) (middleware.InitializeOutput, middleware.Metadata, error) {
		out, md, err := next.HandleInitialize(ctx, in)
		head, ok := in.Parameters.(*s3.HeadObjectInput)
		if !ok || httpStatus(err) != http.StatusNotFound {
			return out, md, err
		}
		a, known := age(aws.ToString(head.Bucket))
		if !known || a >= window {
			return out, md, err
		}
		for _, d := range delays {
			t := time.NewTimer(d)
			select {
			case <-ctx.Done():
				t.Stop()
				return out, md, ctx.Err()
			case <-t.C:
			}
			out, md, err = next.HandleInitialize(ctx, in)
			if httpStatus(err) != http.StatusNotFound {
				break
			}
		}
		return out, md, err
	})
	return func(stack *middleware.Stack) error {
		if window <= 0 || len(delays) == 0 || age == nil {
			return nil
		}
		return stack.Initialize.Add(retry, middleware.After)
	}
}
