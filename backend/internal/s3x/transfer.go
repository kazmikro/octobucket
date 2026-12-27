package s3x

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// PartSize is the part size of multipart uploads and ranged downloads;
// larger objects are transferred in parts.
const PartSize = 16 << 20

// transferConcurrency is how many parts of one object move at once.
const transferConcurrency = 4

// upload stores body at key, in parts read concurrently where body is large.
func upload(
	ctx context.Context, c *s3.Client, q s3kind.Quirks, bucket, key string, body *io.SectionReader,
	m source.Meter, o source.WriteOptions,
) (source.Written, error) {
	acc := Access{Key: o.CustomerKey, quirks: q}
	in := &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
		Body:   body, // an io.ReaderAt: the uploader reads parts concurrently
	}
	if o.IfAbsent {
		in.IfNoneMatch = aws.String("*")
	}
	acc.ApplyPut(in)
	if o.ContentType != "" {
		in.ContentType = aws.String(o.ContentType)
	}
	up := manager.NewUploader(c, func(u *manager.Uploader) {
		u.PartSize = PartSize
		u.Concurrency = transferConcurrency
		if m == nil {
			return
		}
		// Progress = bytes actually sent. Counting reads of body would be
		// wrong: the SDK reads (and hashes) each part before sending it.
		u.ClientOptions = append(u.ClientOptions, func(o *s3.Options) {
			o.HTTPClient = &sendCounter{base: o.HTTPClient, m: m}
		})
	})
	out, err := up.Upload(ctx, in)
	if err != nil {
		// The SDK aborts the multipart upload with the (possibly canceled)
		// request context; make sure no orphaned parts stay billed.
		abortMultipart(ctx, c, bucket, key, err)
		if ctx.Err() != nil {
			return source.Written{}, ctx.Err()
		}
		return source.Written{}, MapError(err)
	}
	written := source.Written{
		VersionID: aws.ToString(out.VersionID),
		ETag:      strings.Trim(aws.ToString(out.ETag), `"`),
	}
	ref := ObjectRef{Bucket: bucket, Key: key, VersionID: written.VersionID}
	written.WithoutKey, err = acc.confirmWrite(ctx, c, ref, written.ETag, body.Size())
	return written, err
}

func abortMultipart(ctx context.Context, c *s3.Client, bucket, key string, err error) {
	var mf manager.MultiUploadFailure
	if errors.As(err, &mf) && mf.UploadID() != "" {
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		_, _ = c.AbortMultipartUpload(actx, &s3.AbortMultipartUploadInput{
			Bucket:   aws.String(bucket),
			Key:      aws.String(key),
			UploadId: aws.String(mf.UploadID()),
		})
		cancel()
	}
}

// download writes the object into w, in ranges fetched concurrently.
func download(ctx context.Context, c *s3.Client, ref ObjectRef, w io.WriterAt, a Access) error {
	in := &s3.GetObjectInput{Bucket: aws.String(ref.Bucket), Key: aws.String(ref.Key)}
	if ref.VersionID != "" {
		in.VersionId = aws.String(ref.VersionID)
	}
	a.ApplyGet(in)
	dl := manager.NewDownloader(c, func(d *manager.Downloader) {
		d.PartSize = PartSize
		d.Concurrency = transferConcurrency
	})
	if _, err := dl.Download(ctx, w, in); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return MapError(err)
	}
	return nil
}

// sendCounter wraps the SDK's HTTP client and counts (and paces) the bytes
// of PUT request bodies: PutObject and UploadPart payloads.
type sendCounter struct {
	base s3.HTTPClient
	m    source.Meter
}

func (c *sendCounter) Do(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPut && req.Body != nil && req.Body != http.NoBody {
		req.Body = &sentBody{ReadCloser: req.Body, ctx: req.Context(), m: c.m}
	}
	return c.base.Do(req)
}

type sentBody struct {
	io.ReadCloser

	ctx context.Context
	m   source.Meter
}

func (b *sentBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if merr := b.m.Sent(b.ctx, n); merr != nil {
		return n, merr
	}
	return n, err
}
