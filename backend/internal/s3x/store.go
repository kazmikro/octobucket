package s3x

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

var (
	_ source.BucketsRuntime     = Runtime{}
	_ source.Buckets            = (*buckets)(nil)
	_ source.BucketCopier       = (*buckets)(nil)
	_ source.KeyValidator       = (*buckets)(nil)
	_ source.DeleteGuard        = (*buckets)(nil)
	_ source.Objects            = (*objects)(nil)
	_ source.KeyValidator       = (*objects)(nil)
	_ source.DeleteGuard        = (*objects)(nil)
	_ source.Exister            = (*objects)(nil)
	_ source.RecoverableDeletes = (*objects)(nil)
	_ source.Versions           = (*objects)(nil)
)

// Buckets opens the buckets of a saved connection of the S3 kind; a
// connection of another kind is refused (kindNotS3).
func (r Runtime) Buckets(_ context.Context, connID string) (source.Buckets, error) {
	q, err := r.clients.Quirks(connID)
	if err != nil {
		return nil, err
	}
	return &buckets{clients: r.clients, connID: connID, quirks: q}, nil
}

// A background operation owns its clients. Region lookups and retries always
// resolve against the same endpoint and credentials, even after a saved edit.
type fixedConnection struct{ target source.Target }

func (f fixedConnection) Target(context.Context, string) (source.Target, error) { return f.target, nil }
func (f fixedConnection) Saved(string) (source.Target, error) {
	t := f.target
	t.Secrets = nil
	return t, nil
}

func (r Runtime) TargetBuckets(ctx context.Context, t source.Target) (source.Buckets, error) {
	fixed := r.clients.snapshot(t)
	return NewRuntime(fixed).Buckets(ctx, t.ConnID)
}

type buckets struct {
	clients *Clients
	connID  string
	quirks  s3kind.Quirks
}

// List also records the creation times the fresh-bucket quirk needs.
func (b *buckets) List(ctx context.Context) ([]Bucket, error) {
	c, _, err := b.clients.For(ctx, b.connID)
	if err != nil {
		return nil, err
	}
	list, err := ListBuckets(ctx, c)
	if err == nil {
		b.clients.SetBuckets(b.connID, list)
	}
	return list, err
}

func (b *buckets) CheckName(name string) error { return CheckBucketName(b.quirks, name) }

// Create makes the bucket in the region of the connection.
func (b *buckets) Create(ctx context.Context, nb source.NewBucket) (Bucket, error) {
	c, settings, err := b.clients.For(ctx, b.connID)
	if err != nil {
		return Bucket{}, err
	}
	err = CreateBucket(ctx, c, b.quirks,
		NewBucket{Name: nb.Name, Region: settings.Region, ObjectLock: nb.ObjectLock})
	if err != nil {
		return Bucket{}, err
	}
	return b.clients.AddBucket(b.connID, nb.Name), nil
}

// Delete reports a bucket gone (notFound) only when the provider confirms it
// (confirmGone): some answer "no such bucket" for a bucket that exists.
func (b *buckets) Delete(ctx context.Context, name string, o source.DeleteBucketOptions) error {
	err := b.delete(ctx, name, o)
	if !isKind(err, rpc.KindNotFound) {
		return err
	}
	c, _, cerr := b.clients.For(ctx, b.connID)
	if cerr != nil {
		return cerr
	}
	if cerr := confirmGone(ctx, c, b.quirks, name, b.clients.bucketAge(b.connID)); cerr != nil {
		return cerr
	}
	return err
}

func (b *buckets) delete(ctx context.Context, name string, o source.DeleteBucketOptions) error {
	c, err := b.clients.ForBucket(ctx, b.connID, name)
	if err != nil {
		return err
	}
	defer b.clients.forgetEmptying(b.connID, name)
	if !o.Force {
		return DeleteBucket(ctx, c, name)
	}
	if err := EmptyBucket(ctx, c, b.quirks, name, o.Progress); err != nil {
		return err
	}
	return DeleteBucket(ctx, c, name)
}

func (b *buckets) Objects(ctx context.Context, bucket string) (source.Objects, error) {
	c, err := b.clients.ForBucket(ctx, b.connID, bucket)
	if err != nil {
		return nil, err
	}
	canEmpty, err := b.clients.EmptiesByRules(b.connID)
	if err != nil {
		return nil, err
	}
	return &objects{
		c: c, connID: b.connID, bucket: bucket, quirks: b.quirks, emptying: b.clients.emptying,
		noEmptying: !canEmpty,
	}, nil
}

// Copy copies on the server, with the clients of the regions of both
// buckets.
func (b *buckets) Copy(
	ctx context.Context, src, dst source.BucketObject, o source.CopyOptions,
) (Copied, error) {
	srcC, err := b.clients.ForBucket(ctx, b.connID, src.Bucket)
	if err != nil {
		return Copied{}, err
	}
	dstC, err := b.clients.ForBucket(ctx, b.connID, dst.Bucket)
	if err != nil {
		return Copied{}, err
	}
	ref := ObjectRef{Bucket: src.Bucket, Key: src.Ref.Key, VersionID: src.Ref.VersionID}
	copied, err := copyObject(ctx, srcC, dstC, ref, dst.Bucket, dst.Ref.Key,
		Access{Key: o.Read.CustomerKey}, Access{Key: o.Write.CustomerKey}, o.PartThreshold, copyConditions{ifAbsent: o.Write.IfAbsent, moving: o.ForMove, quirks: b.quirks})
	return copied, MapError(err)
}

// ValidateKey applies the key rules of S3, which are those of every bucket.
func (*buckets) ValidateKey(key string) error { return ValidateKey(key) }

// DeleteBlocked is that of the objects of every bucket.
func (*buckets) DeleteBlocked(info source.ObjectInfo, now time.Time) error {
	return LockError(info, now)
}

// objects is one bucket, on the client of its region.
type objects struct {
	c        *s3.Client
	connID   string
	bucket   string
	quirks   s3kind.Quirks
	emptying *emptyingCache
	// noEmptying is set where the provider cannot empty a bucket by rules.
	noEmptying bool
}

func (o *objects) ref(r source.ObjectRef) ObjectRef {
	return ObjectRef{Bucket: o.bucket, Key: r.Key, VersionID: r.VersionID}
}

func (o *objects) List(ctx context.Context, r source.ListRequest) (ListPage, error) {
	return List(ctx, o.c, o.bucket, ListOptions{
		Prefix: r.Prefix, Recursive: r.Recursive, Token: r.Token, PageSize: r.PageSize,
	})
}

func (o *objects) Head(ctx context.Context, r source.ObjectRef, ro source.ReadOptions) (ObjectInfo, error) {
	return Head(ctx, o.c, o.ref(r), Access{Key: ro.CustomerKey})
}

func (o *objects) CreateFolder(ctx context.Context, prefix string, wo source.WriteOptions) (string, source.Written, error) {
	return CreateFolder(ctx, o.c, o.bucket, prefix, Access{Key: wo.CustomerKey, quirks: o.quirks})
}

func (o *objects) Delete(
	ctx context.Context, keys, prefixes []string, progress func(done, total int),
) (DeleteResult, error) {
	return Delete(ctx, o.c, o.quirks, o.bucket, keys, prefixes, progress)
}

func (o *objects) Upload(
	ctx context.Context, key string, src io.ReaderAt, size int64, m source.Meter, wo source.WriteOptions,
) (source.Written, error) {
	if wo.IfAbsent {
		if err := o.CheckUploadIfAbsent(ctx, size); err != nil {
			return source.Written{}, err
		}
	}
	return upload(ctx, o.c, o.quirks, o.bucket, key, io.NewSectionReader(src, 0, size), m, wo)
}

func (o *objects) CheckUploadIfAbsent(ctx context.Context, size int64) error {
	limits := o.quirks.ConditionalWrites()
	if size > PartSize {
		if !limits.CompleteMultipart {
			return unsupportedConditionalWrite()
		}
		return checkUnversionedOnly(ctx, o.c, o.bucket, limits)
	}
	return checkConditionalPut(ctx, o.c, o.bucket, limits)
}

// checkConditionalPut tells whether a PutObject into bucket can be made on
// the condition that the key is absent.
func checkConditionalPut(
	ctx context.Context, c *s3.Client, bucket string, limits s3kind.ConditionalWrites,
) error {
	if !limits.Put {
		return unsupportedConditionalWrite()
	}
	return checkUnversionedOnly(ctx, c, bucket, limits)
}

func checkUnversionedOnly(
	ctx context.Context, c *s3.Client, bucket string, limits s3kind.ConditionalWrites,
) error {
	if !limits.UnversionedOnly {
		return nil
	}
	v, err := c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(bucket)})
	if err != nil {
		return MapError(err)
	}
	if v.Status != "" {
		return unsupportedConditionalWrite()
	}
	return nil
}

func (o *objects) CheckCopyIfAbsent(_ context.Context, _ int64) error {
	limits := o.quirks.ConditionalWrites()
	if !limits.CompleteMultipart {
		return unsupportedConditionalWrite()
	}
	return nil
}

func unsupportedConditionalWrite() error {
	return rpc.Errorf(rpc.KindNotImplemented, "the storage cannot guarantee a write to an unoccupied destination")
}

func (o *objects) Download(
	ctx context.Context, r source.ObjectRef, w io.WriterAt, ro source.ReadOptions,
) (source.Downloaded, error) {
	return source.Downloaded{}, download(ctx, o.c, o.ref(r), w, Access{Key: ro.CustomerKey})
}

func (o *objects) Close() error { return nil }

func (*objects) ValidateKey(key string) error { return ValidateKey(key) }

// DeleteBlocked tells a version under Object Lock, which a delete would only
// hide behind a delete marker.
func (*objects) DeleteBlocked(info source.ObjectInfo, now time.Time) error {
	return LockError(info, now)
}

func (o *objects) Exists(ctx context.Context, key string) (bool, error) {
	return Exists(ctx, o.c, o.bucket, key)
}

// DeletesRecoverable is whether versioning keeps what a delete hides.
func (o *objects) DeletesRecoverable(ctx context.Context) (bool, error) {
	v, err := o.c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(o.bucket)})
	switch {
	case err == nil:
		return v.Status == types.BucketVersioningStatusEnabled, nil
	case isCode(err, "NotImplemented", "XNotImplemented"):
		return false, nil
	}
	return false, MapError(err)
}

func (o *objects) ListVersions(ctx context.Context, r source.VersionListRequest) (VersionPage, error) {
	return ListVersions(ctx, o.c, o.bucket, r)
}

func (o *objects) ListDeleted(ctx context.Context, r source.DeletedListRequest) (DeletedPage, error) {
	return ListDeleted(ctx, o.c, o.bucket, r.Prefix, r.Token, r.PageSize)
}

func (o *objects) Restore(
	ctx context.Context, keys []string, progress func(done, total int),
) (RestoreResult, error) {
	return Restore(ctx, o.c, o.quirks, o.bucket, keys, progress)
}

func (o *objects) DeleteVersion(ctx context.Context, r source.ObjectRef) error {
	return DeleteVersion(ctx, o.c, o.bucket, r.Key, r.VersionID)
}

func (o *objects) PromoteVersion(ctx context.Context, r source.ObjectRef, co source.CopyOptions) (source.Written, error) {
	return promoteVersion(ctx, o.c, o.ref(r), Access{Key: co.Read.CustomerKey}, Access{Key: co.Write.CustomerKey}, co.PartThreshold, copyConditions{quirks: o.quirks})
}

// DeleteCopied never purges a version to simulate a move. A conditional
// delete marker can only match an ETag, not a specific version; two versions
// with identical content can have different metadata and protection.
func (o *objects) DeleteCopied(ctx context.Context, info source.ObjectInfo) error {
	if !o.quirks.ConditionalDelete() || info.VersionID != "" || info.ETag == "" {
		return rpc.Errorf(rpc.KindConflict, "copy completed; the provider cannot condition source removal on this object's version")
	}
	if err := unversionedMove(ctx, o.c, o.bucket, info.VersionID); err != nil {
		return err
	}
	_, err := o.c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(info.Key), IfMatch: aws.String(fmt.Sprintf("\"%s\"", info.ETag))})
	return MapError(err)
}

// CheckMoveSource refuses a move DeleteCopied would refuse for every
// object: without a conditional delete, or from a bucket that has or had
// versioning (an object there may be a version of a history).
func (o *objects) CheckMoveSource(ctx context.Context) error {
	if !o.quirks.ConditionalDelete() {
		return rpc.Problemf("mode", source.ProblemMoveUnsupported,
			"the provider cannot safely remove a copied source")
	}
	v, err := o.c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(o.bucket)})
	if err != nil {
		return MapError(err)
	}
	if v.Status != "" {
		return rpc.Problemf("mode", source.ProblemMoveVersioned,
			"a move cannot remove a source from a bucket with versioning without leaving its history")
	}
	return nil
}
