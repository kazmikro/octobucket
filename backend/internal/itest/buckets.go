//go:build integration || realprovider

package itest

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type BucketOptions struct {
	Versioning bool
	ObjectLock bool // implies versioning
}

var nonBucketChars = regexp.MustCompile(`[^a-z0-9-]+`)

// BucketName builds a unique, valid bucket name "itest-<test>-<rand>".
func BucketName(t testing.TB) string {
	base := nonBucketChars.ReplaceAllString(strings.ToLower(t.Name()), "-")
	base = strings.Trim(base, "-")
	if len(base) > 36 {
		base = base[:36]
	}
	return strings.TrimSuffix(fmt.Sprintf("itest-%s-%s", base, hex.EncodeToString(randomBytes(4))), "-")
}

// NewBucket creates an isolated bucket and registers its removal (all versions,
// bypassing governance retention) at test end.
func NewBucket(t testing.TB, c *s3.Client, o BucketOptions) string {
	t.Helper()
	ctx := Ctx(t)
	name := BucketName(t)
	in := &s3.CreateBucketInput{Bucket: aws.String(name)}
	if o.ObjectLock {
		in.ObjectLockEnabledForBucket = aws.Bool(true)
	}
	if _, err := c.CreateBucket(ctx, in); err != nil {
		t.Fatalf("CreateBucket(%s): %v", name, err)
	}
	if o.Versioning && !o.ObjectLock {
		_, err := c.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
			Bucket: aws.String(name),
			VersioningConfiguration: &types.VersioningConfiguration{
				Status: types.BucketVersioningStatusEnabled,
			},
		})
		if err != nil {
			t.Fatalf("PutBucketVersioning(%s): %v", name, err)
		}
	}
	t.Cleanup(func() {
		if err := RemoveBucket(context.Background(), c, name); err != nil {
			t.Errorf("RemoveBucket(%s): %v", name, err)
		}
	})
	return name
}

// RemoveBucket deletes every object version and delete marker (bypassing
// governance retention), aborts multipart uploads and removes the bucket.
// A missing bucket is not an error.
func RemoveBucket(ctx context.Context, c *s3.Client, bucket string) error {
	if _, err := c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)}); err != nil {
		var nf *types.NotFound
		if errors.As(err, &nf) {
			return nil
		}
		return fmt.Errorf("head bucket: %w", err)
	}
	ups := s3.NewListMultipartUploadsPaginator(c,
		&s3.ListMultipartUploadsInput{Bucket: aws.String(bucket)})
	for ups.HasMorePages() {
		page, err := ups.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list uploads: %w", err)
		}
		for _, u := range page.Uploads {
			_, _ = c.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
				Bucket: aws.String(bucket), Key: u.Key, UploadId: u.UploadId,
			})
		}
	}
	err := deleteVersions(ctx, c, bucket, "", func(ids []types.ObjectIdentifier) error {
		out, err := c.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket:                    aws.String(bucket),
			Delete:                    &types.Delete{Objects: ids, Quiet: aws.Bool(true)},
			BypassGovernanceRetention: aws.Bool(true),
		})
		if err != nil {
			return fmt.Errorf("delete versions: %w", err)
		}
		if len(out.Errors) > 0 {
			e := out.Errors[0]
			return fmt.Errorf("delete %s@%s: %s %s", aws.ToString(e.Key), aws.ToString(e.VersionId),
				aws.ToString(e.Code), aws.ToString(e.Message))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if _, err := c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)}); err != nil {
		return fmt.Errorf("delete bucket: %w", err)
	}
	return nil
}

// deleteVersions passes every version and delete marker under prefix to del,
// a page at a time, until none is left.
func deleteVersions(
	ctx context.Context, c *s3.Client, bucket, prefix string,
	del func([]types.ObjectIdentifier) error,
) error {
	in := &s3.ListObjectVersionsInput{Bucket: aws.String(bucket), MaxKeys: aws.Int32(1000)}
	if prefix != "" {
		in.Prefix = aws.String(prefix)
	}
	const maxPages = 100
	// Always list from the start: continuing a listing while deleting skips versions.
	for range maxPages {
		page, err := c.ListObjectVersions(ctx, in)
		if err != nil {
			return fmt.Errorf("list versions: %w", err)
		}
		var ids []types.ObjectIdentifier
		for _, v := range page.Versions {
			ids = append(ids, types.ObjectIdentifier{Key: v.Key, VersionId: v.VersionId})
		}
		for _, m := range page.DeleteMarkers {
			ids = append(ids, types.ObjectIdentifier{Key: m.Key, VersionId: m.VersionId})
		}
		if len(ids) == 0 {
			return nil
		}
		if err := del(ids); err != nil {
			return err
		}
	}
	return fmt.Errorf("%s/%s is not empty after deleting %d pages of versions", bucket, prefix, maxPages)
}
