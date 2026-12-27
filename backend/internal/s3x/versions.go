package s3x

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// VersioningCannotSuspend is the detail of the refusal to suspend versioning.
const VersioningCannotSuspend = "versioningCannotSuspend"

func VersioningProblems() []string { return []string{VersioningCannotSuspend} }

// SetVersioning switches bucket versioning to "Enabled" or "Suspended".
// S3 cannot turn versioning off completely once it was enabled.
func SetVersioning(
	ctx context.Context, c *s3.Client, q s3kind.Quirks, bucket, status string,
) error {
	var st types.BucketVersioningStatus
	switch status {
	case "Enabled":
		st = types.BucketVersioningStatusEnabled
	case "Suspended":
		st = types.BucketVersioningStatusSuspended
	default:
		return rpc.InvalidParamsf(`status must be "Enabled" or "Suspended"`)
	}
	if st == types.BucketVersioningStatusSuspended && !q.VersioningLimits().CanSuspend {
		return rpc.Problemf("status", VersioningCannotSuspend,
			"this provider cannot suspend versioning")
	}
	_, err := c.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
		Bucket:                  aws.String(bucket),
		VersioningConfiguration: &types.VersioningConfiguration{Status: st},
	})
	if isCode(err, "InvalidBucketState") {
		e := rpc.Errorf(rpc.KindConflict,
			"versioning cannot be suspended while Object Lock is enabled on this bucket")
		e.Data.Detail = "InvalidBucketState"
		return e
	}
	return MapError(err)
}

type (
	Version     = source.Version
	VersionPage = source.VersionPage
	// VersionListOptions select one page of object.listVersions.
	VersionListOptions = source.VersionListRequest
)

type versionToken struct {
	Key       string `json:"k"`
	VersionID string `json:"v,omitempty"`
}

func encodeToken(t versionToken) string {
	b, _ := json.Marshal(t)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeToken(s string) (versionToken, error) {
	var t versionToken
	if s == "" {
		return t, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(b, &t)
	}
	if err != nil {
		return t, rpc.InvalidParamsf("invalid pageToken")
	}
	return t, nil
}

// mergeVersions combines the separate version and delete-marker lists of a
// ListObjectVersions page into S3 order: key ascending, newest first. The
// modification time is all that orders a version against a marker; for two
// with the same timestamp (a put and a delete within one millisecond) the
// true order is not known, and the version is listed first.
func mergeVersions(out *s3.ListObjectVersionsOutput) []Version {
	vs := make([]Version, 0, len(out.Versions)+len(out.DeleteMarkers))
	for _, v := range out.Versions {
		vs = append(vs, Version{
			Key:          aws.ToString(v.Key),
			VersionID:    aws.ToString(v.VersionId),
			IsLatest:     aws.ToBool(v.IsLatest),
			Size:         aws.ToInt64(v.Size),
			LastModified: aws.ToTime(v.LastModified),
			ETag:         strings.Trim(aws.ToString(v.ETag), `"`),
			StorageClass: string(v.StorageClass),
		})
	}
	for _, m := range out.DeleteMarkers {
		vs = append(vs, Version{
			Key:            aws.ToString(m.Key),
			VersionID:      aws.ToString(m.VersionId),
			IsLatest:       aws.ToBool(m.IsLatest),
			IsDeleteMarker: true,
			LastModified:   aws.ToTime(m.LastModified),
		})
	}
	sort.SliceStable(vs, func(i, j int) bool {
		a, b := vs[i], vs[j]
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		if a.IsLatest != b.IsLatest {
			return a.IsLatest
		}
		return a.LastModified.After(b.LastModified)
	})
	return vs
}

func ListVersions(
	ctx context.Context, c *s3.Client, bucket string, opts VersionListOptions,
) (VersionPage, error) {
	tok, err := decodeToken(opts.Token)
	if err != nil {
		return VersionPage{}, err
	}
	in := &s3.ListObjectVersionsInput{
		Bucket:  aws.String(bucket),
		MaxKeys: aws.Int32(pageSize(opts.PageSize)),
	}
	switch {
	case opts.Key != "":
		in.Prefix = aws.String(opts.Key)
	default:
		in.Prefix = aws.String(opts.Prefix)
		if !opts.Recursive {
			in.Delimiter = aws.String("/")
		}
	}
	if tok.Key != "" {
		in.KeyMarker = aws.String(tok.Key)
		if tok.VersionID != "" {
			in.VersionIdMarker = aws.String(tok.VersionID)
		}
	}
	out, err := c.ListObjectVersions(ctx, in)
	if err != nil {
		return VersionPage{}, MapError(err)
	}
	vs := mergeVersions(out)
	page := VersionPage{
		Prefixes: make([]string, 0, len(out.CommonPrefixes)),
		Versions: make([]Version, 0, len(vs)),
	}
	if opts.Key == "" {
		for _, p := range out.CommonPrefixes {
			page.Prefixes = append(page.Prefixes, aws.ToString(p.Prefix))
		}
	}
	pastKey := false
	for _, v := range vs {
		switch {
		case opts.Key != "" && v.Key != opts.Key:
			if v.Key > opts.Key {
				pastKey = true
			}
			continue
		case opts.Key == "" && !opts.Recursive && v.Key == opts.Prefix &&
			strings.HasSuffix(v.Key, "/"):
			continue // the current folder's own marker
		}
		page.Versions = append(page.Versions, v)
	}
	// Markers are opaque (MinIO returns e.g. "key[minio_cache:v2,return:]"),
	// so never compare them with keys; stop only once later keys were seen.
	if aws.ToBool(out.IsTruncated) && !pastKey {
		page.NextToken = encodeToken(versionToken{
			Key:       aws.ToString(out.NextKeyMarker),
			VersionID: aws.ToString(out.NextVersionIdMarker),
		})
	}
	return page, nil
}

// DeleteVersion permanently deletes one version (or delete marker). A
// refusal caused by Object Lock is reported as KindLocked.
func DeleteVersion(ctx context.Context, c *s3.Client, bucket, key, versionID string) error {
	if versionID == "" {
		return rpc.InvalidParamsf("versionId is required")
	}
	_, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket:    aws.String(bucket),
		Key:       aws.String(key),
		VersionId: aws.String(versionID),
	})
	if err == nil {
		return nil
	}
	return refusal(ctx, c, bucket, key, versionID, err)
}

// PromoteVersion makes an older version current by copying it on top of the
// key: a new version with the same content, metadata, content headers, tags,
// and storage class (see CopyObject).
func PromoteVersion(
	ctx context.Context, c *s3.Client, ref ObjectRef, src, dst Access, copyLimit int64,
) (source.Written, error) {
	return promoteVersion(ctx, c, ref, src, dst, copyLimit, copyConditions{})
}

func promoteVersion(ctx context.Context, c *s3.Client, ref ObjectRef, src, dst Access, copyLimit int64, conditions copyConditions) (source.Written, error) {
	copied, err := copyObject(ctx, c, c, ref, ref.Bucket, ref.Key, src, dst, copyLimit, conditions)
	var re *rpc.Error
	if errors.As(err, &re) &&
		(re.Data.Detail == "MethodNotAllowed" || re.Data.Detail == "405") {
		return source.Written{}, rpc.Errorf(rpc.KindValidation,
			"a delete marker cannot be made current; restore the object instead")
	}
	w := source.Written{VersionID: copied.VersionID, ETag: copied.ETag, WithoutKey: copied.WithoutKey}
	return w, err
}
