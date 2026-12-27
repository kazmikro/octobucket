package s3x

import (
	"context"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// DefaultPageSize is the number of keys requested per listing page; it is
// also the S3 maximum.
const DefaultPageSize = 1000

// ListOptions select one page of a listing.
type ListOptions struct {
	Prefix string
	// Recursive lists every key under Prefix; otherwise sub-"folders" come
	// back as prefixes.
	Recursive bool
	Token     string
	PageSize  int // 0 or over DefaultPageSize: DefaultPageSize
}

func pageSize(n int) int32 {
	if n <= 0 || n > DefaultPageSize {
		n = DefaultPageSize
	}
	return int32(n)
}

type Object = source.Object

type ListPage = source.ObjectPage

// List returns one page of keys. Without Recursive the folder marker object
// equal to the prefix itself is hidden.
func List(ctx context.Context, c *s3.Client, bucket string, opts ListOptions) (ListPage, error) {
	in := &s3.ListObjectsV2Input{
		Bucket:  aws.String(bucket),
		Prefix:  aws.String(opts.Prefix),
		MaxKeys: aws.Int32(pageSize(opts.PageSize)),
	}
	if !opts.Recursive {
		in.Delimiter = aws.String("/")
	}
	if opts.Token != "" {
		in.ContinuationToken = aws.String(opts.Token)
	}
	out, err := c.ListObjectsV2(ctx, in)
	if err != nil {
		return ListPage{}, MapError(err)
	}
	page := ListPage{
		Prefixes: make([]string, 0, len(out.CommonPrefixes)),
		Objects:  make([]Object, 0, len(out.Contents)),
	}
	for _, p := range out.CommonPrefixes {
		page.Prefixes = append(page.Prefixes, aws.ToString(p.Prefix))
	}
	for _, o := range out.Contents {
		key := aws.ToString(o.Key)
		if !opts.Recursive && key == opts.Prefix && strings.HasSuffix(key, "/") {
			continue // the folder marker of the current folder
		}
		page.Objects = append(page.Objects, Object{
			Key:          key,
			Size:         aws.ToInt64(o.Size),
			LastModified: aws.ToTime(o.LastModified),
			ETag:         strings.Trim(aws.ToString(o.ETag), `"`),
			StorageClass: string(o.StorageClass),
		})
	}
	if aws.ToBool(out.IsTruncated) {
		page.NextToken = aws.ToString(out.NextContinuationToken)
	}
	return page, nil
}

type (
	ObjectInfo = source.ObjectInfo
	Encryption = source.Encryption
)

const (
	EncryptionCustomerKey = source.EncryptionCustomerKey
	EncryptionS3          = source.EncryptionServerKey
	EncryptionKMS         = source.EncryptionKMS
	EncryptionNotDetected = source.EncryptionNotDetected
	EncryptionUnknown     = source.EncryptionUnknown
	EncryptionNoKey       = source.EncryptionNoKey
	EncryptionKeyMismatch = source.EncryptionKeyMismatch
)

func headRaw(
	ctx context.Context, c *s3.Client, ref ObjectRef, a Access,
) (*s3.HeadObjectOutput, error) {
	in := headInput(ref)
	a.applyHead(in)
	out, err := c.HeadObject(ctx, in)
	if err != nil {
		return nil, headError(ctx, c, ref, a, err)
	}
	return out, nil
}

func Head(ctx context.Context, c *s3.Client, ref ObjectRef, a Access) (ObjectInfo, error) {
	out, err := headRaw(ctx, c, ref, a)
	if err != nil {
		return ObjectInfo{}, err
	}
	return objectInfo(ref.Key, out), nil
}

func objectInfo(key string, out *s3.HeadObjectOutput) ObjectInfo {
	sc := string(out.StorageClass)
	if sc == "" {
		sc = "STANDARD"
	}
	info := ObjectInfo{
		Key:          key,
		Size:         aws.ToInt64(out.ContentLength),
		LastModified: aws.ToTime(out.LastModified),
		ETag:         strings.Trim(aws.ToString(out.ETag), `"`),
		StorageClass: sc,
		ContentType:  aws.ToString(out.ContentType),
		VersionID:    aws.ToString(out.VersionId),
		Metadata:     out.Metadata,
		LockMode:     string(out.ObjectLockMode),
		RetainUntil:  out.ObjectLockRetainUntilDate,
		LegalHold:    out.ObjectLockLegalHoldStatus == types.ObjectLockLegalHoldStatusOn,
		Encryption:   encryptionOf(out),
	}
	if info.Metadata == nil {
		info.Metadata = map[string]string{}
	}
	return info
}

func encryptionOf(out *s3.HeadObjectOutput) Encryption {
	switch {
	case aws.ToString(out.SSECustomerAlgorithm) != "":
		return Encryption{Mode: EncryptionCustomerKey}
	case out.ServerSideEncryption == types.ServerSideEncryptionAes256:
		return Encryption{Mode: EncryptionS3}
	case out.ServerSideEncryption == types.ServerSideEncryptionAwsKms,
		out.ServerSideEncryption == types.ServerSideEncryptionAwsKmsDsse:
		return Encryption{Mode: EncryptionKMS, KMSKeyID: aws.ToString(out.SSEKMSKeyId)}
	case out.ServerSideEncryption == "":
		return Encryption{Mode: EncryptionNotDetected}
	}
	return Encryption{Mode: EncryptionUnknown}
}

// ValidateKey rejects keys S3 cannot store or the UI cannot address.
func ValidateKey(key string) error {
	switch {
	case key == "":
		return rpc.InvalidParamsf("key must not be empty")
	case len(key) > 1024:
		return rpc.Errorf(rpc.KindValidation, "key is longer than 1024 bytes")
	}
	return nil
}

// CreateFolder stores a zero-byte "folder marker" object "<prefix>/".
func CreateFolder(
	ctx context.Context, c *s3.Client, bucket, prefix string, a Access,
) (string, source.Written, error) {
	if strings.TrimRight(prefix, "/") == "" {
		return "", source.Written{}, rpc.Errorf(rpc.KindValidation, "folder name must not be empty")
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if err := ValidateKey(prefix); err != nil {
		return "", source.Written{}, err
	}
	in := &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(prefix),
		Body:   strings.NewReader(""),
	}
	a.ApplyPut(in)
	out, err := c.PutObject(ctx, in)
	if err != nil {
		return "", source.Written{}, MapError(err)
	}
	w := source.Written{
		VersionID: aws.ToString(out.VersionId), ETag: strings.Trim(aws.ToString(out.ETag), `"`),
	}
	ref := ObjectRef{Bucket: bucket, Key: prefix, VersionID: w.VersionID}
	w.WithoutKey, err = a.confirmWrite(ctx, c, ref, w.ETag, 0)
	return prefix, w, err
}

type Usage = source.Usage

// Count sums current objects under a prefix (recursive).
func Count(ctx context.Context, c *s3.Client, bucket, prefix string) (Usage, error) {
	var u Usage
	p := s3.NewListObjectsV2Paginator(c, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return u, MapError(err)
		}
		for _, o := range page.Contents {
			u.Objects++
			u.Bytes += aws.ToInt64(o.Size)
		}
	}
	return u, nil
}

// Exists reports whether a current object exists at key.
func Exists(ctx context.Context, c *s3.Client, bucket, key string) (bool, error) {
	_, err := headRaw(ctx, c, ObjectRef{Bucket: bucket, Key: key}, Access{})
	if err == nil {
		return true, nil
	}
	switch rpc.AsError(err).Kind() {
	case rpc.KindNotFound:
		return false, nil
	case rpc.KindKeyRequired:
		return true, nil // there, but unreadable without its key
	}
	return false, err
}
