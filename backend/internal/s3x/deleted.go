package s3x

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

type (
	Deleted     = source.Deleted
	DeletedPage = source.DeletedPage
)

type keyAgg struct {
	key          string
	deleted      bool
	topMarkers   bool // still counting leading delete markers
	d            Deleted
	versionCount int
}

func (a *keyAgg) add(v Version) {
	if a.versionCount == 0 && a.d.Markers == 0 { // first (newest) entry of the key
		a.deleted = v.IsDeleteMarker
		a.topMarkers = v.IsDeleteMarker
		if v.IsDeleteMarker {
			a.d.DeletedAt = v.LastModified
		}
	}
	if v.IsDeleteMarker {
		if a.topMarkers {
			a.d.Markers++
		}
		return
	}
	a.topMarkers = false
	if a.versionCount == 0 {
		a.d.LastVersionID = v.VersionID
		a.d.LastSize = v.Size
		a.d.LastModified = v.LastModified
		a.d.LastStorageClass = v.StorageClass
	}
	a.versionCount++
}

// maxScanRequests bounds the work of one ListDeleted call so the UI stays
// responsive on huge buckets; the caller continues with NextToken.
const maxScanRequests = 20

// ListDeleted scans versions under prefix (recursively) and returns keys
// whose latest version is a delete marker.
func ListDeleted(
	ctx context.Context, c *s3.Client, bucket, prefix, token string, size int,
) (DeletedPage, error) {
	limit := int(pageSize(size))
	tok, err := decodeToken(token)
	if err != nil {
		return DeletedPage{}, err
	}
	page := DeletedPage{Items: []Deleted{}}
	in := &s3.ListObjectVersionsInput{Bucket: aws.String(bucket), Prefix: aws.String(prefix)}
	if tok.Key != "" {
		in.KeyMarker = aws.String(tok.Key) // resume after a fully processed key
	}

	var cur *keyAgg
	finish := func() {
		if cur != nil && cur.deleted {
			cur.d.Key = cur.key
			cur.d.VersionCount = cur.versionCount
			if cur.versionCount == 0 {
				cur.d.RestoreBlocked = SkipNoVersions
			}
			page.Items = append(page.Items, cur.d)
		}
	}
	for req := 0; ; req++ {
		out, err := c.ListObjectVersions(ctx, in)
		if err != nil {
			return page, MapError(err)
		}
		for _, v := range mergeVersions(out) {
			page.Scanned++
			if cur == nil || v.Key != cur.key {
				if cur != nil {
					finish()
					if len(page.Items) >= limit || req >= maxScanRequests {
						page.NextToken = encodeToken(versionToken{Key: cur.key})
						return page, nil
					}
				}
				cur = &keyAgg{key: v.Key}
			}
			cur.add(v)
		}
		if !aws.ToBool(out.IsTruncated) {
			finish()
			return page, nil
		}
		in.KeyMarker = out.NextKeyMarker
		in.VersionIdMarker = out.NextVersionIdMarker
	}
}

// leadingMarkers returns the delete markers above the newest data version
// (vs is newest first) and whether any data version exists below them.
func leadingMarkers(vs []Version) (markers []Version, hasData bool) {
	for _, v := range vs {
		if !v.IsDeleteMarker {
			return markers, true
		}
		markers = append(markers, v)
	}
	return markers, false
}

// keyVersions returns every version of exactly key, newest first.
func keyVersions(ctx context.Context, c *s3.Client, bucket, key string) ([]Version, error) {
	var all []Version
	token := ""
	for {
		page, err := ListVersions(ctx, c, bucket, VersionListOptions{Key: key, Token: token})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Versions...)
		if page.NextToken == "" {
			return all, nil
		}
		token = page.NextToken
	}
}

type (
	RestoreResult  = source.RestoreResult
	RestoreSkip    = source.RestoreSkip
	RestoreFailure = source.RestoreFailure
)

const (
	SkipNotDeleted = source.SkipNotDeleted
	SkipNoVersions = source.SkipNoVersions
)

// Restore removes every delete marker above the newest real version of each
// key, making that version current again. No data is copied.
func Restore(
	ctx context.Context, c *s3.Client, q s3kind.Quirks, bucket string, keys []string,
	progress func(done, total int),
) (RestoreResult, error) {
	res := RestoreResult{Skipped: []RestoreSkip{}, Errors: []RestoreFailure{}}
	fail := func(key string, err error) {
		var re *rpc.Error
		if !errors.As(MapError(err), &re) {
			re = rpc.Errorf(rpc.KindInternal, "%v", err)
		}
		res.Errors = append(res.Errors,
			RestoreFailure{Key: key, Kind: re.Kind(), Message: re.Message})
	}
	for i, key := range keys {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if progress != nil {
			progress(i, len(keys))
		}
		vs, err := keyVersions(ctx, c, bucket, key)
		if err != nil {
			fail(key, err)
			continue
		}
		top, hasData := leadingMarkers(vs)
		markers := make([]types.ObjectIdentifier, 0, len(top))
		for _, v := range top {
			markers = append(markers, types.ObjectIdentifier{
				Key:       aws.String(key),
				VersionId: aws.String(v.VersionID),
			})
		}
		switch {
		case len(markers) == 0:
			res.Skipped = append(res.Skipped, RestoreSkip{Key: key, Reason: SkipNotDeleted})
			continue
		case !hasData:
			res.Skipped = append(res.Skipped, RestoreSkip{Key: key, Reason: SkipNoVersions})
			continue
		}
		_, errs, err := deleteBatch(ctx, c, bucket, markers, q.DeleteChunk())
		if err != nil {
			fail(key, err)
			continue
		}
		if len(errs) > 0 {
			kind := rpc.KindInternal
			if errs[0].Code == "AccessDenied" {
				kind = rpc.KindAccessDenied
			}
			res.Errors = append(res.Errors,
				RestoreFailure{Key: key, Kind: kind, Message: errs[0].Message})
			continue
		}
		res.Restored++
	}
	if progress != nil {
		progress(len(keys), len(keys))
	}
	return res, nil
}
