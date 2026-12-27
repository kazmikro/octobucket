package s3x

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// MaxSingleCopy is the largest object CopyObject handles; larger versions
// are copied in parts.
const MaxSingleCopy = 5 << 30

type Copied = source.Copied

// copyAttrs are the settings of the source a copy keeps beyond its content.
type copyAttrs struct {
	storageClass types.StorageClass
	sse          types.ServerSideEncryption
	kmsKeyID     *string
	bucketKey    *bool
}

// copyTarget is where a copy goes, and the client of that bucket's region.
type copyTarget struct {
	c      *s3.Client
	bucket string
	key    string
}

func attrsOf(h *s3.HeadObjectOutput) copyAttrs {
	var a copyAttrs
	if h.StorageClass != "" && h.StorageClass != types.StorageClassStandard {
		a.storageClass = h.StorageClass
	}
	switch h.ServerSideEncryption {
	case types.ServerSideEncryptionAwsKms, types.ServerSideEncryptionAwsKmsDsse:
		a.sse, a.kmsKeyID, a.bucketKey = h.ServerSideEncryption, h.SSEKMSKeyId, h.BucketKeyEnabled
	case types.ServerSideEncryptionAes256:
		a.sse = h.ServerSideEncryption
	}
	return a
}

// CopyObject copies an object (or one version of it) on the server: the copy
// has the same content, metadata, content headers, tags and storage class.
// The source is examined with srcC and read with srcAcc; the copy is made
// with dstC (the client of the destination bucket's region) and encrypted
// with dstAcc: the same access keeps the encryption as it is, a different
// key re-encrypts. Provider-managed encryption of the source is kept unless
// dstAcc has a customer key. copyLimit is the size above which a multipart
// copy is used (0 = MaxSingleCopy).
func CopyObject(
	ctx context.Context, srcC, dstC *s3.Client, src ObjectRef, dstBucket, dstKey string,
	srcAcc, dstAcc Access, copyLimit int64,
) (Copied, error) {
	return copyObject(ctx, srcC, dstC, src, dstBucket, dstKey, srcAcc, dstAcc, copyLimit, copyConditions{})
}

type copyConditions struct {
	ifAbsent bool
	moving   bool
	quirks   s3kind.Quirks
}

func copyObject(ctx context.Context, srcC, dstC *s3.Client, src ObjectRef, dstBucket, dstKey string, srcAcc, dstAcc Access, copyLimit int64, cond copyConditions) (Copied, error) {
	if cond.moving && !cond.quirks.ConditionalDelete() {
		return Copied{}, rpc.Errorf(rpc.KindNotImplemented, "the provider cannot safely remove a copied source")
	}
	if copyLimit <= 0 {
		copyLimit = MaxSingleCopy
	}
	dstAcc.quirks = cond.quirks
	h, err := headRaw(ctx, srcC, src, srcAcc)
	if err != nil {
		return Copied{}, err
	}
	res := Copied{Source: objectInfo(src.Key, h)}
	if cond.moving {
		if err := LockError(res.Source, time.Now()); err != nil {
			return Copied{}, err
		}
		if err := unversionedMove(ctx, srcC, src.Bucket, res.Source.VersionID); err != nil {
			return Copied{}, err
		}
	}
	if src.VersionID == "" {
		src.VersionID = aws.ToString(h.VersionId)
	}
	if (src.VersionID == "" || src.VersionID == "null") && aws.ToString(h.ETag) == "" {
		return Copied{}, rpc.Errorf(rpc.KindConflict, "the source supplied no version or ETag for a consistent copy")
	}
	var (
		noneMatch   *string
		copyOptions []func(*s3.Options)
		putEmpty    bool
	)
	single := aws.ToInt64(h.ContentLength) <= copyLimit
	if cond.ifAbsent {
		limits := cond.quirks.ConditionalWrites()
		switch {
		case single && limits.CopyHeader != "":
			copyOptions = append(copyOptions, s3.WithAPIOptions(smithyhttp.SetHeaderValue(limits.CopyHeader, "*")))
		case h.ContentLength != nil && *h.ContentLength == 0 && limits.Put:
			// Servers without a condition for CopyObject may refuse
			// multipart uploads to some keys (MinIO: keys ending in "/",
			// folder markers); an empty object needs no parts.
			if err := checkConditionalPut(ctx, dstC, dstBucket, limits); err != nil {
				return Copied{}, err
			}
			putEmpty = true
		case limits.CompleteMultipart:
			// Use the commit condition even for a one-part copy on servers
			// which only enforce it on multipart completion.
			single = false
			noneMatch = aws.String("*")
		default:
			return Copied{}, unsupportedConditionalWrite()
		}
	}
	dst := copyTarget{c: dstC, bucket: dstBucket, key: dstKey}
	attrs := attrsOf(h)
	if dstAcc.Key != nil {
		// One request cannot ask for two kinds of server-side encryption.
		attrs.sse, attrs.kmsKeyID, attrs.bucketKey = "", nil, nil
	}
	size := int64(-1)
	if h.ContentLength != nil {
		size = *h.ContentLength
	}
	confirm := func() (Copied, error) {
		ref := ObjectRef{Bucket: dstBucket, Key: dstKey, VersionID: res.VersionID}
		res.WithoutKey, err = dstAcc.confirmWrite(ctx, dstC, ref, res.ETag, size)
		return res, err
	}
	if putEmpty {
		res.VersionID, res.ETag, err = putEmptyCopy(ctx, srcC, src, dst, srcAcc, dstAcc, h, attrs)
		if err != nil {
			return Copied{}, err
		}
		return confirm()
	}
	if single {
		// MetadataDirective/TaggingDirective default to COPY.
		in := &s3.CopyObjectInput{
			Bucket:               aws.String(dstBucket),
			Key:                  aws.String(dstKey),
			CopySource:           aws.String(copySource(src)),
			CopySourceIfMatch:    h.ETag,
			StorageClass:         attrs.storageClass,
			ServerSideEncryption: attrs.sse,
			SSEKMSKeyId:          attrs.kmsKeyID,
			BucketKeyEnabled:     attrs.bucketKey,
		}
		applyCopy(in, srcAcc, dstAcc)
		out, err := dstC.CopyObject(ctx, in, copyOptions...)
		if err != nil {
			return Copied{}, MapError(err)
		}
		res.VersionID = aws.ToString(out.VersionId)
		if out.CopyObjectResult != nil {
			res.ETag = strings.Trim(aws.ToString(out.CopyObjectResult.ETag), `"`)
		}
		if res.ETag == "" {
			return Copied{}, rpc.Errorf(rpc.KindProtocol, "the server did not confirm the copied object")
		}
		return confirm()
	}
	if aws.ToInt64(h.ContentLength) > copyLimit && (src.VersionID == "" || src.VersionID == "null") && cond.quirks != nil && !cond.quirks.ConditionalPartCopy() {
		return Copied{}, rpc.Errorf(rpc.KindNotImplemented, "the provider cannot pin all copied parts to an unversioned source")
	}
	tags, err := objectTagging(ctx, srcC, src)
	if err != nil {
		return Copied{}, err
	}
	res.VersionID, res.ETag, err = multipartCopy(
		ctx, src, dst, srcAcc, dstAcc, h, attrs, tags, copyLimit, noneMatch)
	if err != nil {
		return Copied{}, err
	}
	return confirm()
}

// copySource builds the URL-encoded "bucket/key[?versionId=...]" value.
func copySource(ref ObjectRef) string {
	parts := strings.Split(ref.Key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	s := ref.Bucket + "/" + strings.Join(parts, "/")
	if ref.VersionID != "" {
		s += "?versionId=" + url.QueryEscape(ref.VersionID)
	}
	return s
}

// objectTagging returns the tags of an object or version as a Tagging header
// value ("" when there are none or the provider has no tagging).
func objectTagging(ctx context.Context, c *s3.Client, ref ObjectRef) (string, error) {
	in := &s3.GetObjectTaggingInput{Bucket: aws.String(ref.Bucket), Key: aws.String(ref.Key)}
	if ref.VersionID != "" {
		in.VersionId = aws.String(ref.VersionID)
	}
	out, err := c.GetObjectTagging(ctx, in)
	if isCode(err, "NotImplemented", "XNotImplemented") {
		return "", nil
	}
	if err != nil {
		return "", MapError(err)
	}
	v := url.Values{}
	for _, t := range out.TagSet {
		v.Add(aws.ToString(t.Key), aws.ToString(t.Value))
	}
	return v.Encode(), nil
}

func multipartCopy(
	ctx context.Context, src ObjectRef, dst copyTarget, srcAcc, dstAcc Access,
	h *s3.HeadObjectOutput, attrs copyAttrs, tags string, partSize int64, noneMatch *string,
) (versionID, etag string, err error) {
	c := dst.c
	source := copySource(src)
	// A multipart upload starts empty: everything CopyObject would copy is
	// set explicitly.
	create := &s3.CreateMultipartUploadInput{
		Bucket:               aws.String(dst.bucket),
		Key:                  aws.String(dst.key),
		Metadata:             h.Metadata,
		ContentType:          h.ContentType,
		CacheControl:         h.CacheControl,
		ContentDisposition:   h.ContentDisposition,
		ContentEncoding:      h.ContentEncoding,
		ContentLanguage:      h.ContentLanguage,
		Expires:              h.Expires,
		StorageClass:         attrs.storageClass,
		ServerSideEncryption: attrs.sse,
		SSEKMSKeyId:          attrs.kmsKeyID,
		BucketKeyEnabled:     attrs.bucketKey,
	}
	dstAcc.applyCreateMultipart(create)
	if tags != "" {
		create.Tagging = aws.String(tags)
	}
	up, err := c.CreateMultipartUpload(ctx, create)
	if err != nil {
		return "", "", MapError(err)
	}
	if aws.ToString(up.UploadId) == "" {
		return "", "", rpc.Errorf(rpc.KindProtocol, "the server did not return an upload ID")
	}
	abort := func() {
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, _ = c.AbortMultipartUpload(actx, &s3.AbortMultipartUploadInput{
			Bucket:   aws.String(dst.bucket),
			Key:      aws.String(dst.key),
			UploadId: up.UploadId,
		})
	}
	size := aws.ToInt64(h.ContentLength)
	parts := make([]types.CompletedPart, 0, (size+partSize-1)/partSize)
	for n, off := int32(1), int64(0); off < size || n == 1; n, off = n+1, off+partSize {
		end := min(off+partSize, size) - 1
		part := &s3.UploadPartCopyInput{
			Bucket:            aws.String(dst.bucket),
			Key:               aws.String(dst.key),
			UploadId:          up.UploadId,
			PartNumber:        aws.Int32(n),
			CopySource:        aws.String(source),
			CopySourceIfMatch: h.ETag,
		}
		if size > partSize {
			part.CopySourceRange = aws.String(fmt.Sprintf("bytes=%d-%d", off, end))
		}
		applyPartCopy(part, srcAcc, dstAcc)
		out, err := c.UploadPartCopy(ctx, part)
		if err != nil {
			abort()
			return "", "", MapError(err)
		}
		if out.CopyPartResult == nil || aws.ToString(out.CopyPartResult.ETag) == "" {
			abort()
			return "", "", rpc.Errorf(rpc.KindProtocol, "the server did not confirm the copied part")
		}
		parts = append(parts,
			types.CompletedPart{PartNumber: aws.Int32(n), ETag: out.CopyPartResult.ETag})
	}
	complete := &s3.CompleteMultipartUploadInput{
		Bucket:          aws.String(dst.bucket),
		Key:             aws.String(dst.key),
		UploadId:        up.UploadId,
		IfNoneMatch:     noneMatch,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	}
	hKey := dstAcc.headers()
	complete.SSECustomerAlgorithm, complete.SSECustomerKey, complete.SSECustomerKeyMD5 = hKey.algorithm, hKey.key, hKey.keyMD5
	done, err := c.CompleteMultipartUpload(ctx, complete)
	if err != nil {
		abort()
		return "", "", MapError(err)
	}
	etag = strings.Trim(aws.ToString(done.ETag), `"`)
	if etag == "" {
		abort()
		return "", "", rpc.Errorf(rpc.KindProtocol, "the server did not confirm the completed multipart copy")
	}
	return aws.ToString(done.VersionId), etag, nil
}

// putEmptyCopy writes an empty source anew with If-None-Match. Everything
// CopyObject would copy is set explicitly, as for a multipart copy; the source
// is examined again after its tags are read, so that the copy has those of
// the object examined, as a part copy pinned to its ETag would.
func putEmptyCopy(
	ctx context.Context, srcC *s3.Client, src ObjectRef, dst copyTarget, srcAcc, dstAcc Access,
	h *s3.HeadObjectOutput, attrs copyAttrs,
) (versionID, etag string, err error) {
	tags, err := objectTagging(ctx, srcC, src)
	if err != nil {
		return "", "", err
	}
	again, err := headRaw(ctx, srcC, src, srcAcc)
	if err != nil {
		return "", "", err
	}
	if aws.ToString(again.ETag) != aws.ToString(h.ETag) ||
		aws.ToString(again.VersionId) != aws.ToString(h.VersionId) {
		return "", "", rpc.Errorf(rpc.KindConflict, "the source changed during the copy")
	}
	in := &s3.PutObjectInput{
		Bucket:               aws.String(dst.bucket),
		Key:                  aws.String(dst.key),
		Body:                 strings.NewReader(""),
		IfNoneMatch:          aws.String("*"),
		Metadata:             h.Metadata,
		ContentType:          h.ContentType,
		CacheControl:         h.CacheControl,
		ContentDisposition:   h.ContentDisposition,
		ContentEncoding:      h.ContentEncoding,
		ContentLanguage:      h.ContentLanguage,
		Expires:              h.Expires,
		StorageClass:         attrs.storageClass,
		ServerSideEncryption: attrs.sse,
		SSEKMSKeyId:          attrs.kmsKeyID,
		BucketKeyEnabled:     attrs.bucketKey,
	}
	if tags != "" {
		in.Tagging = aws.String(tags)
	}
	dstAcc.ApplyPut(in)
	out, err := dst.c.PutObject(ctx, in)
	if err != nil {
		return "", "", MapError(err)
	}
	etag = strings.Trim(aws.ToString(out.ETag), `"`)
	if etag == "" {
		return "", "", rpc.Errorf(rpc.KindProtocol, "the server did not confirm the copied object")
	}
	return aws.ToString(out.VersionId), etag, nil
}

func unversionedMove(ctx context.Context, c *s3.Client, bucket, version string) error {
	if version == "" {
		// An object created before versioning was enabled may have no version
		// header. Confirm the bucket state before a copy and again at deletion.
		out, err := c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(bucket)})
		if err != nil {
			return MapError(err)
		}
		if out.Status == "" {
			return nil
		}
	}
	return rpc.Errorf(rpc.KindConflict, "move cannot safely remove this version while preserving its history")
}
