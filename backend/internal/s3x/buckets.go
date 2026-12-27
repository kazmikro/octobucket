package s3x

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// Bucket is one entry of bucket.list.
type Bucket = source.Bucket

// BucketInfo is the lazily loaded detail shown next to a bucket.
type BucketInfo struct {
	Name string `json:"name"`
	// Versioning is "Enabled", "Suspended" or "" (never enabled).
	Versioning string `json:"versioning"`
	ObjectLock bool   `json:"objectLock"`
	// EmptySince is the day lifecycle rules started emptying the bucket (see
	// ScheduleEmpty).
	EmptySince string `json:"emptySince,omitempty"`
	// EmptyExpected is the day the emptying should be done by (see
	// EmptyExpected).
	EmptyExpected string `json:"emptyExpected,omitempty"`
	// WritesRefused is set while writes into the bucket are refused
	// (uploads, copies, new folders, restoring and promoting versions, jobs
	// into it): the code and params of the refusal, for a client to disable
	// those actions with its text.
	WritesRefused *Refusal `json:"writesRefused,omitempty"`
	// Unreadable lists the settings the server did not show (Info*), whose
	// fields above are then empty: unknown, not off.
	Unreadable []string `json:"unreadable"`
}

// Refusal is the code of a refusal with the values its text shows.
type Refusal struct {
	Reason string         `json:"reason"`
	Params map[string]any `json:"params,omitempty"`
}

// Settings of BucketInfo.Unreadable.
const (
	InfoVersioning = "versioning"
	InfoObjectLock = "objectLock"
	InfoEmptying   = "emptying"
)

// Emptying tells whether a provider can empty a bucket by lifecycle rules.
type Emptying bool

const (
	EmptyingByRules Emptying = true
	NoEmptying      Emptying = false
)

type NewBucket struct {
	Name   string
	Region string
	// ObjectLock enables Object Lock; it cannot be turned off later.
	ObjectLock bool
}

func ListBuckets(ctx context.Context, c *s3.Client) ([]Bucket, error) {
	var out []Bucket
	in := &s3.ListBucketsInput{}
	for {
		page, err := c.ListBuckets(ctx, in)
		if err != nil {
			return nil, MapError(err)
		}
		for _, b := range page.Buckets {
			out = append(out,
				Bucket{Name: aws.ToString(b.Name), Created: aws.ToTime(b.CreationDate)})
		}
		if aws.ToString(page.ContinuationToken) == "" {
			return out, nil
		}
		in.ContinuationToken = page.ContinuationToken
	}
}

// GetBucketInfo reads the versioning, Object Lock and emptying state of a
// bucket, each on its own: a setting the server refuses to show (no
// permission, a server error) is listed in Unreadable and the others are
// still reported; only an error about the bucket or the connection as a
// whole (no such bucket, network, TLS, credentials) fails the call. A feature
// the server does not implement reads as off: what a client may use comes
// from connection.profile. A provider that cannot empty a bucket by rules
// (NoEmptying) is not asked about the emptying.
func GetBucketInfo(
	ctx context.Context, c *s3.Client, bucket string, e Emptying,
) (BucketInfo, error) {
	info := BucketInfo{Name: bucket, Unreadable: []string{}}
	unreadable := func(part string, err error) error {
		mapped := MapError(err)
		if !settingUnreadable(mapped) {
			return mapped
		}
		info.Unreadable = append(info.Unreadable, part)
		return nil
	}
	v, err := c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{
		Bucket: aws.String(bucket),
	})
	switch {
	case err == nil:
		info.Versioning = string(v.Status)
	case isCode(err, "NotImplemented", "XNotImplemented"):
	default:
		if err := unreadable(InfoVersioning, err); err != nil {
			return info, err
		}
	}
	lc, err := c.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{
		Bucket: aws.String(bucket),
	})
	switch {
	case err == nil:
		info.ObjectLock = lc.ObjectLockConfiguration != nil &&
			lc.ObjectLockConfiguration.ObjectLockEnabled == types.ObjectLockEnabledEnabled
	case isCode(err, "ObjectLockConfigurationNotFoundError", "ObjectLockConfigurationNotFound",
		"NoSuchObjectLockConfiguration"):
	case isCode(err, "NotImplemented", "XNotImplemented"):
	default:
		if err := unreadable(InfoObjectLock, err); err != nil {
			return info, err
		}
	}
	if e == NoEmptying {
		return info, nil
	}
	since, known, err := readEmptySince(ctx, c, bucket)
	switch {
	case err != nil:
		if err := unreadable(InfoEmptying, err); err != nil {
			return info, err
		}
	case !known:
		info.Unreadable = append(info.Unreadable, InfoEmptying)
	}
	info.EmptySince = since
	info.EmptyExpected = EmptyExpected(since, info.Versioning != "")
	if since != "" {
		info.WritesRefused = refusalOf(emptyingRefusal(
			emptying{since: since, expected: info.EmptyExpected}))
	}
	return info, nil
}

// settingUnreadable tells an error that refuses one setting of a bucket
// from one about the bucket or the connection.
func settingUnreadable(err error) bool {
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!isKind(err, rpc.KindNotFound, rpc.KindNetwork, rpc.KindTLS, rpc.KindAuth, rpc.KindCanceled)
}

// bucketNameTexts are the English messages of the bucket name problems.
var bucketNameTexts = map[string]string{
	s3kind.BucketNameLength: "the name is too short or too long",
	s3kind.BucketNameChars: "only lowercase letters, digits, dots and hyphens; " +
		"must start and end with a letter or digit",
	s3kind.BucketNameAdjacent: "dots and hyphens cannot be adjacent",
	s3kind.BucketNameIP:       "must not look like an IP address",
	s3kind.BucketNameReserved: "the provider reserves this prefix or suffix",
}

// CheckBucketName applies the provider's naming rules; the error carries the
// problem code as its detail.
func CheckBucketName(q s3kind.Quirks, name string) error {
	p := q.ValidateBucketName(name)
	if p.Code == "" {
		return nil
	}
	e := rpc.Problemf("name", p.Code, "invalid bucket name: %s", bucketNameTexts[p.Code])
	if p.Params != nil {
		e = e.WithParams(p.Params)
	}
	return e
}

// Codes of a bucket create whose result is not the bucket asked for.
const (
	// DetailBucketExists: the account has a bucket of that name already.
	DetailBucketExists = "bucketExists"
	// DetailBucketLockUnconfirmed: the provider answered that the bucket was
	// created, but does not show Object Lock enabled on it.
	DetailBucketLockUnconfirmed = "bucketLockUnconfirmed"
)

// createdBefore is how much earlier than the provider's answer to a create
// the creation date of the bucket it made may lie (the time the request took
// and the clocks, where the answer has no date).
const createdBefore = 5 * time.Minute

// CreateBucket creates a bucket and makes sure the result is the bucket
// asked for: S3 answers 200 to a create of a bucket the account owns in
// us-east-1 (and resets its ACLs), so a name already listed is refused before
// anything is sent, and after the create a listed creation date older than
// the request, or Object Lock asked for but not shown, is reported instead of
// success. Nothing is deleted or changed then.
func CreateBucket(ctx context.Context, c *s3.Client, q s3kind.Quirks, b NewBucket) error {
	if err := CheckBucketName(q, b.Name); err != nil {
		return err
	}
	list, err := ListBuckets(ctx, c)
	switch {
	case isKind(err, rpc.KindAccessDenied):
	case err != nil:
		return err
	case listed(list, b.Name) != nil:
		return bucketExists(b.Name)
	}
	in := &s3.CreateBucketInput{Bucket: aws.String(b.Name)}
	if b.ObjectLock {
		in.ObjectLockEnabledForBucket = aws.Bool(true)
	}
	q.PrepareCreateBucket(in, b.Region)
	start := time.Now()
	out, err := c.CreateBucket(ctx, in)
	if isCode(err, "BucketAlreadyOwnedByYou") {
		return bucketExists(b.Name)
	}
	if err != nil {
		return MapError(err)
	}
	answered, ok := awsmiddleware.GetServerTime(out.ResultMetadata)
	if !ok {
		answered = start
	}
	return checkCreated(ctx, c, b, answered)
}

// checkCreated tells a bucket the create made from one that was there.
func checkCreated(ctx context.Context, c *s3.Client, b NewBucket, answered time.Time) error {
	if list, err := ListBuckets(ctx, c); err == nil {
		if got := listed(list, b.Name); got != nil && !got.Created.IsZero() &&
			got.Created.Before(answered.Add(-createdBefore)) {
			return bucketExists(b.Name)
		}
	}
	if !b.ObjectLock {
		return nil
	}
	lc, err := c.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{
		Bucket: aws.String(b.Name),
	})
	if errors.Is(err, context.Canceled) {
		return err
	}
	if err != nil || lc.ObjectLockConfiguration == nil ||
		lc.ObjectLockConfiguration.ObjectLockEnabled != types.ObjectLockEnabledEnabled {
		return rpc.Errorf(rpc.KindConflict,
			"the provider answered that bucket %s was created, but does not show Object Lock "+
				"enabled on it: a bucket of that name may have existed in the account before",
			b.Name).WithDetail(DetailBucketLockUnconfirmed)
	}
	return nil
}

func bucketExists(name string) error {
	return rpc.Errorf(rpc.KindConflict, "a bucket named %s already exists in this account", name).
		WithDetail(DetailBucketExists)
}

func listed(list []Bucket, name string) *Bucket {
	i := slices.IndexFunc(list, func(b Bucket) bool { return b.Name == name })
	if i < 0 {
		return nil
	}
	return &list[i]
}

// Codes of a bucket delete the provider refused or did not confirm.
const (
	// DetailBucketNotEmpty: the provider still holds objects in the bucket
	// (written meanwhile, or listed for a while after their deletion).
	DetailBucketNotEmpty = "bucketNotEmpty"
	// DetailBucketBusy: another operation on the bucket is under way at the
	// provider (OperationAborted).
	DetailBucketBusy = "bucketBusy"
	// DetailBucketGoneUnconfirmed: the provider answered that the bucket
	// does not exist, but it may still exist (see confirmGone).
	DetailBucketGoneUnconfirmed = "bucketGoneUnconfirmed"
)

// BucketProblems are the codes of the bucket methods.
func BucketProblems() []string {
	return []string{
		DetailBucketNotEmpty, DetailBucketBusy, DetailBucketGoneUnconfirmed, DetailBucketExists,
		DetailBucketLockUnconfirmed,
	}
}

// DeleteBucket removes an empty bucket; a non-empty one yields KindConflict.
func DeleteBucket(ctx context.Context, c *s3.Client, name string) error {
	_, err := c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(name)})
	switch {
	case isCode(err, "BucketNotEmpty"):
		return rpc.AsError(MapError(err)).WithDetail(DetailBucketNotEmpty)
	case isCode(err, "OperationAborted"):
		return rpc.AsError(MapError(err)).WithDetail(DetailBucketBusy)
	}
	return MapError(err)
}

// confirmGone checks a "no such bucket" answer about name, given by any
// request of a bucket delete. Only a bucket the provider shows nowhere is
// gone: a HEAD of it answers 404 too, a fresh listing of the connection does
// not show it (unless the credentials may not list buckets), and it is not
// young enough for the provider to answer so although it exists (the
// FreshBucket window; a bucket of unknown age counts as young where the
// provider has such a window). Otherwise the bucket and its data may still
// be there and the delete is not reported as done.
func confirmGone(
	ctx context.Context, c *s3.Client, q s3kind.Quirks, name string, age BucketAgeFunc,
) error {
	unconfirmed := func(why string) error {
		return rpc.Errorf(rpc.KindConflict,
			"the provider answered that bucket %s does not exist, but %s: it may still exist",
			name, why).WithDetail(DetailBucketGoneUnconfirmed)
	}
	if window, _ := q.FreshBucket(); window > 0 {
		a, known := age(name)
		if !known || a < window {
			return unconfirmed("the provider answers so for a while after a bucket is created")
		}
	}
	_, err := c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(name)})
	if err == nil || httpStatus(err) != http.StatusNotFound {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return unconfirmed("a HEAD of it did not answer the same")
	}
	list, err := ListBuckets(ctx, c)
	switch {
	case isKind(err, rpc.KindAccessDenied):
	case err != nil:
		return err
	case listed(list, name) != nil:
		return unconfirmed("the bucket list still shows it")
	}
	return nil
}

// EmptyBucket deletes every object version, delete marker and unfinished
// multipart upload. progress receives the running count of removed items.
// Object Lock retention is NOT bypassed: locked versions produce an error.
func EmptyBucket(
	ctx context.Context, c *s3.Client, q s3kind.Quirks, bucket string, progress func(done int),
) error {
	ups := s3.NewListMultipartUploadsPaginator(c, &s3.ListMultipartUploadsInput{
		Bucket: aws.String(bucket),
	})
	for ups.HasMorePages() {
		page, err := ups.NextPage(ctx)
		if err != nil {
			if isCode(err, "NotImplemented", "XNotImplemented") {
				break
			}
			return MapError(err)
		}
		for _, u := range page.Uploads {
			_, err := c.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
				Bucket:   aws.String(bucket),
				Key:      u.Key,
				UploadId: u.UploadId,
			})
			if err != nil && !isCode(err, "NoSuchUpload") {
				return MapError(err)
			}
		}
	}

	// Delete page by page, always listing from the start again: continuing a
	// paginated listing while deleting what it returned skips versions (seen
	// with MinIO beyond 1000 versions).
	done := 0
	for round := 0; ; round++ {
		if round > 100000 {
			return rpc.Errorf(rpc.KindInternal, "bucket %s does not get empty", bucket)
		}
		ids, err := firstStored(ctx, c, bucket, maxDeleteBatch)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		n, errs, err := deleteBatch(ctx, c, bucket, ids, q.DeleteChunk())
		done += n
		if progress != nil {
			progress(done)
		}
		if err != nil {
			return err
		}
		if len(errs) > 0 {
			e := errs[0]
			kind := rpc.KindInternal
			if e.Code == "AccessDenied" {
				kind = rpc.KindLocked // versions are protected (Object Lock) or not deletable
			}
			return rpc.Errorf(kind, "cannot delete %s (%s): %s", e.Key, e.Code, e.Message)
		}
	}
}

// firstStored returns up to n of what is stored in the bucket: versions and
// delete markers, or the objects where the server has no versions API.
func firstStored(
	ctx context.Context, c *s3.Client, bucket string, n int32,
) ([]types.ObjectIdentifier, error) {
	page, err := c.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{
		Bucket:  aws.String(bucket),
		MaxKeys: aws.Int32(n),
	})
	if notImplemented(err) {
		objs, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:  aws.String(bucket),
			MaxKeys: aws.Int32(n),
		})
		if err != nil {
			return nil, MapError(err)
		}
		ids := make([]types.ObjectIdentifier, 0, len(objs.Contents))
		for _, o := range objs.Contents {
			ids = append(ids, types.ObjectIdentifier{Key: o.Key})
		}
		return ids, nil
	}
	if err != nil {
		return nil, MapError(err)
	}
	ids := make([]types.ObjectIdentifier, 0, len(page.Versions)+len(page.DeleteMarkers))
	for _, v := range page.Versions {
		ids = append(ids, types.ObjectIdentifier{Key: v.Key, VersionId: v.VersionId})
	}
	for _, m := range page.DeleteMarkers {
		ids = append(ids, types.ObjectIdentifier{Key: m.Key, VersionId: m.VersionId})
	}
	return ids, nil
}

func isCode(err error, codes ...string) bool {
	var ae smithy.APIError
	if !errors.As(err, &ae) {
		return false
	}
	for _, c := range codes {
		if ae.ErrorCode() == c {
			return true
		}
	}
	return false
}
