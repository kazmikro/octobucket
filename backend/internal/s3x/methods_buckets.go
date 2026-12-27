package s3x

import (
	"context"
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const (
	MethodBucketInfo    = "bucket.info"
	MethodSetVersioning = "bucket.setVersioning"
)

type versioningParams struct {
	bucketRef

	Status string `json:"status"`
}

func (p versioningParams) Validate() error {
	return firstErr(p.bucketRef.Validate(), required("status", p.Status))
}

var _ rpc.Validator = (*versioningParams)(nil)

func (r Runtime) bucketMethods() []source.Method {
	return []source.Method{
		method(MethodBucketInfo, inBucket(r, r.bucketInfo)),
		changesProfile(needs(source.FeatureVersioning,
			method(MethodSetVersioning, inBucket(r, r.setVersioning)))),
	}
}

// bucketInfo also refreshes the emptying state the guard of writes uses,
// so that both tell the same.
func (r Runtime) bucketInfo(ctx context.Context, c *s3.Client, p bucketRef) (BucketInfo, error) {
	k := bucketKey{connID: p.ConnID, bucket: p.Bucket}
	_, gen, _ := r.clients.emptying.lookup(k)
	canEmpty, err := r.clients.EmptiesByRules(p.ConnID)
	if err != nil {
		return BucketInfo{}, err
	}
	info, err := GetBucketInfo(ctx, c, p.Bucket, Emptying(canEmpty))
	if err == nil && !slices.Contains(info.Unreadable, InfoEmptying) {
		r.clients.emptying.store(k, gen, emptying{since: info.EmptySince, expected: info.EmptyExpected})
	}
	return info, err
}

func (r Runtime) setVersioning(ctx context.Context, c *s3.Client, p versioningParams) (rpc.Empty, error) {
	q, err := r.clients.Quirks(p.ConnID)
	if err != nil {
		return rpc.Empty{}, err
	}
	return rpc.Empty{}, SetVersioning(ctx, c, q, p.Bucket, p.Status)
}
