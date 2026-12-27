package s3x

import (
	"context"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

const (
	// maxDeleteBatch is the DeleteObjects limit.
	maxDeleteBatch = 1000
	// brokenDeleteRetries is how often a chunk whose answer broke off is
	// sent again (only when that is safe, see deleteBatch).
	brokenDeleteRetries = 2
)

type (
	DeleteFailure = source.DeleteFailure
	DeleteResult  = source.DeleteResult
)

// deleteBatch deletes ids chunk at a time and returns every key the server
// refused.
//
// A chunk whose answer broke off after the server accepted it (the server
// usually finishes the deletion anyway) is sent again only if every id names
// a version: deleting a version twice is harmless, while deleting a key twice
// in a versioned bucket leaves a second delete marker.
func deleteBatch(
	ctx context.Context, c *s3.Client, bucket string, ids []types.ObjectIdentifier, chunk int,
) (int, []DeleteFailure, error) {
	deleted := 0
	var errs []DeleteFailure
	for len(ids) > 0 {
		n := min(len(ids), chunk)
		chunk := ids[:n]
		var (
			out *s3.DeleteObjectsOutput
			err error
		)
		for try := 0; ; try++ {
			out, err = c.DeleteObjects(ctx, &s3.DeleteObjectsInput{
				Bucket: aws.String(bucket),
				Delete: &types.Delete{Objects: chunk, Quiet: aws.Bool(true)},
			})
			if err == nil || try == brokenDeleteRetries || !answerBroke(err) ||
				!allVersioned(chunk) {
				break
			}
		}
		if err != nil {
			return deleted, errs, MapError(err)
		}
		deleted += n - len(out.Errors)
		for _, e := range out.Errors {
			errs = append(errs, DeleteFailure{
				Key:     aws.ToString(e.Key),
				Code:    aws.ToString(e.Code),
				Message: aws.ToString(e.Message),
				Kind:    failureKind(aws.ToString(e.Code)),
			})
		}
		ids = ids[n:]
	}
	return deleted, errs, nil
}

// failureKind is the rpc error kind of a key DeleteObjects refused.
func failureKind(code string) string {
	if code == "AccessDenied" {
		return rpc.KindAccessDenied
	}
	return rpc.KindInternal
}

func allVersioned(ids []types.ObjectIdentifier) bool {
	for _, id := range ids {
		if aws.ToString(id.VersionId) == "" {
			return false
		}
	}
	return true
}

// Delete removes keys and, recursively, everything under prefixes. In a
// versioned bucket this creates delete markers. progress receives (done, total)
// where total grows while prefixes are being expanded. On an error the result
// is what was done before it.
func Delete(
	ctx context.Context, c *s3.Client, q s3kind.Quirks, bucket string, keys, prefixes []string,
	progress func(done, total int),
) (DeleteResult, error) {
	res := DeleteResult{Errors: []DeleteFailure{}}
	total := len(keys)
	report := func() {
		if progress != nil {
			progress(res.Deleted+res.Failed, total)
		}
	}
	flush := func(ids []types.ObjectIdentifier) error {
		n, errs, err := deleteBatch(ctx, c, bucket, ids, q.DeleteChunk())
		res.Deleted += n
		for _, f := range errs {
			res.Fail(f)
		}
		report()
		return err
	}

	ids := make([]types.ObjectIdentifier, 0, len(keys))
	for _, k := range keys {
		if err := ValidateKey(k); err != nil {
			return res, err
		}
		ids = append(ids, types.ObjectIdentifier{Key: aws.String(k)})
	}
	if len(ids) > 0 {
		if err := flush(ids); err != nil {
			return res, err
		}
	}
	for _, prefix := range prefixes {
		if prefix == "" || !strings.HasSuffix(prefix, "/") {
			return res, rpc.InvalidParamsf("prefix %q must be non-empty and end with '/'", prefix)
		}
		p := s3.NewListObjectsV2Paginator(c, &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket),
			Prefix: aws.String(prefix),
		})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				return res, MapError(err)
			}
			batch := make([]types.ObjectIdentifier, 0, len(page.Contents))
			for _, o := range page.Contents {
				batch = append(batch, types.ObjectIdentifier{Key: o.Key})
			}
			total += len(batch)
			if err := flush(batch); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}
