package source

import "context"

// BucketsRuntime is the Runtime of a kind whose storage is divided into
// buckets (containers).
type BucketsRuntime interface {
	// Buckets opens the buckets of the saved connection connID.
	Buckets(ctx context.Context, connID string) (Buckets, error)
	TargetBucketsRuntime
}

// TargetBucketsRuntime opens the immutable target selected for a background operation.
type TargetBucketsRuntime interface {
	TargetBuckets(ctx context.Context, target Target) (Buckets, error)
}

// Buckets lists, creates and deletes the buckets of a connection and opens
// their Objects. Its errors are rpc errors. Where the rules of its Objects
// are the same in every bucket, a Buckets is a KeyValidator and a
// DeleteGuard as well: copies apply them without opening a bucket.
type Buckets interface {
	List(ctx context.Context) ([]Bucket, error)
	// CheckName applies the naming rules without a request; a problem is a
	// coded field error (rpc.Problemf).
	CheckName(name string) error
	Create(ctx context.Context, b NewBucket) (Bucket, error)
	// Delete removes an empty bucket, or with Force everything in it first.
	Delete(ctx context.Context, name string, o DeleteBucketOptions) error
	Objects(ctx context.Context, bucket string) (Objects, error)
}

type NewBucket struct {
	Name string
	// ObjectLock creates the bucket with Object Lock, which cannot be
	// turned off later; kinds without it refuse it.
	ObjectLock bool
}

type DeleteBucketOptions struct {
	Force bool
	// Progress, when not nil, receives the running count of what Force
	// removed.
	Progress func(done int)
}

// BucketCopier is a Buckets that copies an object between buckets of its
// connection on the server.
type BucketCopier interface {
	Copy(ctx context.Context, src, dst BucketObject, o CopyOptions) (Copied, error)
}
