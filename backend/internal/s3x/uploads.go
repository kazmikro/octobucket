package s3x

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// Upload is an unfinished multipart upload.
type Upload struct {
	Key       string    `json:"key"`
	UploadID  string    `json:"uploadId"`
	Initiated time.Time `json:"initiated"`
	Parts     int       `json:"parts"`
	Size      int64     `json:"size"`
}

// UploadRef identifies an upload to abort.
type UploadRef struct {
	Key      string `json:"key"`
	UploadID string `json:"uploadId"`
}

// AbortResult reports bucket.abortUploads. AlreadyGone counts the uploads
// that no longer existed when they were aborted (finished or aborted
// elsewhere meanwhile).
type AbortResult struct {
	Aborted     int             `json:"aborted"`
	AlreadyGone int             `json:"alreadyGone"`
	Errors      []DeleteFailure `json:"errors"`
}

// AbortPlan is what bucket.abortUploads with the same filter would abort,
// for the user to confirm: how many, initiated when, with how many parts and
// bytes (summed over the uploads they were counted of; Uncounted: those they
// were not). Plan names the set: the abort is refused for another one.
type AbortPlan struct {
	Count     int        `json:"count"`
	Oldest    *time.Time `json:"oldest,omitempty"`
	Newest    *time.Time `json:"newest,omitempty"`
	Parts     int        `json:"parts"`
	Size      int64      `json:"size"`
	Uncounted int        `json:"uncounted,omitempty"`
	Plan      string     `json:"plan"`
}

// AbortPlanChanged: bucket.abortUploads without the plan of the set it would
// abort now (none given, or the uploads changed since the plan).
const AbortPlanChanged = "abortPlanChanged"

func UploadProblems() []string { return []string{AbortPlanChanged} }

// maxCountedUploads bounds ListParts calls per listing.
const maxCountedUploads = 200

// ListUploads lists unfinished multipart uploads (parts and size counted for
// the first maxCountedUploads).
func ListUploads(ctx context.Context, c *s3.Client, bucket string) ([]Upload, error) {
	out, err := listUploads(ctx, c, bucket)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if i >= maxCountedUploads {
			out[i].Parts = -1
			continue
		}
		pp := s3.NewListPartsPaginator(c, &s3.ListPartsInput{
			Bucket:   aws.String(bucket),
			Key:      aws.String(out[i].Key),
			UploadId: aws.String(out[i].UploadID),
		})
		for pp.HasMorePages() {
			page, err := pp.NextPage(ctx)
			if err != nil {
				if isCode(err, "NoSuchUpload") {
					break // finished or aborted meanwhile
				}
				return nil, MapError(err)
			}
			for _, part := range page.Parts {
				out[i].Parts++
				out[i].Size += aws.ToInt64(part.Size)
			}
		}
	}
	if out == nil {
		out = []Upload{}
	}
	return out, nil
}

func listUploads(ctx context.Context, c *s3.Client, bucket string) ([]Upload, error) {
	var out []Upload
	p := s3.NewListMultipartUploadsPaginator(c, &s3.ListMultipartUploadsInput{
		Bucket: aws.String(bucket),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, MapError(err)
		}
		for _, u := range page.Uploads {
			out = append(out, Upload{
				Key:       aws.ToString(u.Key),
				UploadID:  aws.ToString(u.UploadId),
				Initiated: aws.ToTime(u.Initiated),
			})
		}
	}
	return out, nil
}

// MaxAbortUploadsDays is the most days bucket.abortUploads accepts in
// olderThanDays (the multipartUploads params of a profile tell clients).
const MaxAbortUploadsDays = s3kind.MaxAbortUploadsDays

// selectUploads is what an abort takes of the listing: the given uploads
// that still exist, or (without refs) those initiated before the time.
func selectUploads(all []Upload, refs []UploadRef, initiatedBefore time.Time) []Upload {
	var out []Upload
	for _, u := range all {
		switch {
		case len(refs) > 0:
			if slices.Contains(refs, UploadRef{Key: u.Key, UploadID: u.UploadID}) {
				out = append(out, u)
			}
		case u.Initiated.Before(initiatedBefore):
			out = append(out, u)
		}
	}
	return out
}

// abortPlanID names a set of uploads, whatever their order.
func abortPlanID(sel []Upload) string {
	ids := make([]string, 0, len(sel))
	for _, u := range sel {
		ids = append(ids, u.Key+"\x00"+u.UploadID)
	}
	slices.Sort(ids)
	return revisionOf([]byte(strings.Join(ids, "\n")))
}

func planOf(sel []Upload) AbortPlan {
	p := AbortPlan{Count: len(sel), Plan: abortPlanID(sel)}
	for _, u := range sel {
		t := u.Initiated
		if p.Oldest == nil || t.Before(*p.Oldest) {
			p.Oldest = &t
		}
		if p.Newest == nil || t.After(*p.Newest) {
			p.Newest = &t
		}
		if u.Parts < 0 {
			p.Uncounted++
			continue
		}
		p.Parts += u.Parts
		p.Size += u.Size
	}
	return p
}

// PlanAbortUploads is what AbortUploads with the same filter would abort now.
func PlanAbortUploads(
	ctx context.Context, c *s3.Client, bucket string, refs []UploadRef, initiatedBefore time.Time,
) (AbortPlan, error) {
	all, err := ListUploads(ctx, c, bucket)
	if err != nil {
		return AbortPlan{}, err
	}
	return planOf(selectUploads(all, refs, initiatedBefore)), nil
}

// AbortUploads aborts the given uploads, or (when refs is empty) all uploads
// initiated before that time, as listed now; only when they are the set of
// plan (PlanAbortUploads), else nothing is aborted (AbortPlanChanged).
func AbortUploads(
	ctx context.Context, c *s3.Client, bucket string, refs []UploadRef, initiatedBefore time.Time,
	plan string,
) (AbortResult, error) {
	res := AbortResult{Errors: []DeleteFailure{}}
	all, err := listUploads(ctx, c, bucket)
	if err != nil {
		return res, err
	}
	sel := selectUploads(all, refs, initiatedBefore)
	if err := checkAbortPlan(sel, plan); err != nil {
		return res, err
	}
	for _, u := range sel {
		_, err := c.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
			Bucket:   aws.String(bucket),
			Key:      aws.String(u.Key),
			UploadId: aws.String(u.UploadID),
		})
		switch {
		case err == nil:
			res.Aborted++
		case isCode(err, "NoSuchUpload"):
			res.AlreadyGone++
		default:
			code := rpc.AsError(MapError(err)).Kind()
			res.Errors = append(res.Errors,
				DeleteFailure{Key: u.Key, Code: code, Message: err.Error()})
		}
	}
	return res, nil
}

func checkAbortPlan(sel []Upload, plan string) error {
	if plan == abortPlanID(sel) {
		return nil
	}
	return rpc.Errorf(rpc.KindConflict,
		"the uploads to abort are not those of the plan (%d now); plan again", len(sel)).
		WithDetail(AbortPlanChanged).WithParams(map[string]any{"count": len(sel)})
}
