package s3x

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// Emptying a bucket on the provider side: two lifecycle rules that expire
// everything (the usual way to clear a large bucket without millions of
// DeleteObjects calls). The start date is part of the rule ID, so it is kept
// with the bucket itself (bucket.getLifecycle and bucket.info report it).
//
//	octobucket-empty-2026-11-19          current + noncurrent versions,
//	                                    unfinished uploads after 1 day
//	octobucket-empty-2026-11-19-markers  delete markers without versions
//	                                    (cannot share a rule with Expiration.Days)
const (
	EmptyRulePrefix = "octobucket-empty-"
	markersSuffix   = "-markers"
)

// Parts of the emptying a provider may not take over (ScheduleEmpty warnings).
const (
	EmptyMissCurrent  = "current"  // current versions are not expired
	EmptyMissVersions = "versions" // old versions are not deleted
	EmptyMissMarkers  = "markers"  // leftover delete markers stay
	EmptyMissUploads  = "uploads"  // unfinished uploads are not aborted
	// EmptyUnconfirmed: the provider accepted the rules, but reading them
	// back failed or did not show them, so what it stored is not known.
	EmptyUnconfirmed = "unconfirmed"
)

// EmptyWarnings are the warnings of ScheduleEmpty.
func EmptyWarnings() []string {
	return []string{
		EmptyMissCurrent, EmptyMissVersions, EmptyMissMarkers, EmptyMissUploads, EmptyUnconfirmed,
	}
}

// EmptyState tells whether a bucket is being emptied by lifecycle and whether
// it is empty already (no versions, delete markers or unfinished uploads).
type EmptyState struct {
	Scheduled bool `json:"scheduled"`
	// Since is the day the rules were added (YYYY-MM-DD, UTC).
	Since string `json:"since,omitempty"`
	// Expected is the day the emptying should be done by (see EmptyExpected).
	Expected string `json:"expected,omitempty"`
	Empty    bool   `json:"empty"`
}

func IsEmptyRule(id string) bool { return strings.HasPrefix(id, EmptyRulePrefix) }

// ScheduleEmpty adds (or renews) the emptying rules and keeps all other rules.
// Providers differ in which actions they accept: a rejected configuration is
// retried without aborting uploads, and what the server did not keep (read
// back) is reported as Miss* codes, or EmptyUnconfirmed when the rules could
// not be read back.
func ScheduleEmpty(
	ctx context.Context, c *s3.Client, q s3kind.Quirks, bucket string, now time.Time,
) ([]string, error) {
	cur, err := GetLifecycle(ctx, c, bucket)
	if err != nil {
		return nil, err
	}
	keep := withoutEmptyRules(cur)
	id := EmptyRulePrefix + now.UTC().Format(time.DateOnly)
	main := LifecycleRule{
		ID:                  id,
		Enabled:             true,
		ExpirationDays:      1,
		NoncurrentDays:      1,
		AbortIncompleteDays: 1,
	}
	markers := LifecycleRule{ID: id + markersSuffix, Enabled: true, ExpiredDeleteMarker: true}
	noncurrent := q.LifecycleLimits().Noncurrent
	rules := func() []LifecycleRule {
		if !noncurrent {
			return append(keep, main)
		}
		return append(keep, main, markers)
	}
	ids := []string{main.ID}
	if noncurrent {
		ids = append(ids, markers.ID)
	} else {
		main.NoncurrentDays = 0
	}

	if _, err := PutLifecycle(ctx, c, bucket, rules()); err != nil {
		if isKind(err, rpc.KindAccessDenied, rpc.KindNetwork, rpc.KindAuth, rpc.KindTLS) {
			return nil, err
		}
		main.AbortIncompleteDays = 0
		if _, err2 := PutLifecycle(ctx, c, bucket, rules()); err2 != nil {
			return nil, err // the first, more telling error
		}
	}

	back, err := readBackLifecycle(ctx, c, bucket, ids, q.ReadBackDelays())
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Accepted but not shown (some providers apply lifecycle settings with a
	// delay): whether they dropped any part is not known.
	if err != nil || !hasRules(back, []string{main.ID}) {
		return []string{EmptyUnconfirmed}, nil
	}
	var gotMain, gotMarkers *LifecycleRule
	for i := range back {
		switch back[i].ID {
		case main.ID:
			gotMain = &back[i]
		case markers.ID:
			gotMarkers = &back[i]
		}
	}
	miss := []string{}
	if gotMain == nil || gotMain.ExpirationDays != 1 {
		miss = append(miss, EmptyMissCurrent)
	}
	if noncurrent && (gotMain == nil || gotMain.NoncurrentDays != 1) {
		miss = append(miss, EmptyMissVersions)
	}
	if noncurrent && (gotMarkers == nil || !gotMarkers.ExpiredDeleteMarker) {
		miss = append(miss, EmptyMissMarkers)
	}
	if gotMain == nil || gotMain.AbortIncompleteDays != 1 {
		miss = append(miss, EmptyMissUploads)
	}
	return miss, nil
}

// CancelEmpty removes the emptying rules and keeps all others.
func CancelEmpty(ctx context.Context, c *s3.Client, bucket string) error {
	cur, err := GetLifecycle(ctx, c, bucket)
	if err != nil {
		return err
	}
	keep := withoutEmptyRules(cur)
	if len(keep) == len(cur) {
		return nil
	}
	_, err = PutLifecycle(ctx, c, bucket, keep)
	return err
}

// GetEmptyState reads the rules (best effort: a provider without lifecycle is
// simply "not scheduled") and checks for any remaining data.
func GetEmptyState(ctx context.Context, c *s3.Client, bucket string) (EmptyState, error) {
	var st EmptyState
	if rules, err := GetLifecycle(ctx, c, bucket); err == nil {
		st.Since = emptySince(rules)
		st.Scheduled = st.Since != ""
		st.Expected = EmptyExpectedFor(ctx, c, bucket, st.Since)
	}
	ids, err := firstStored(ctx, c, bucket, 1)
	if err != nil {
		return st, err
	}
	st.Empty = len(ids) == 0
	if st.Empty {
		u, err := c.ListMultipartUploads(ctx, &s3.ListMultipartUploadsInput{
			Bucket:     aws.String(bucket),
			MaxUploads: aws.Int32(1),
		})
		switch {
		case err == nil:
			st.Empty = len(u.Uploads) == 0
		case isCode(err, "NotImplemented", "XNotImplemented"):
		default:
			return st, MapError(err)
		}
	}
	return st, nil
}

// EmptyExpected estimates the day (YYYY-MM-DD, UTC) by which a bucket emptied
// since `since` no longer holds what was in it that day ("" without since).
// An expiration of 1 day makes an object due at the first midnight UTC at
// least a day after it was written, so everything of day S is due on S+2;
// providers run lifecycle about once a day (AWS documents up to 48 hours),
// so it is gone around S+3. With versioning the expiration only adds a
// delete marker: the old version is due a day after that (S+4), and the
// marker it leaves goes in a later run (S+5).
func EmptyExpected(since string, versioned bool) string {
	day, err := time.Parse(time.DateOnly, since)
	if err != nil {
		return ""
	}
	days := 3
	if versioned {
		days = 5
	}
	return day.AddDate(0, 0, days).Format(time.DateOnly)
}

// EmptyExpectedFor is EmptyExpected for a bucket, asking it about versioning.
func EmptyExpectedFor(ctx context.Context, c *s3.Client, bucket, since string) string {
	if since == "" {
		return ""
	}
	return EmptyExpected(since, versioned(ctx, c, bucket))
}

// versioned reports whether a bucket keeps old versions (versioning enabled
// or suspended); false when unknown.
func versioned(ctx context.Context, c *s3.Client, bucket string) bool {
	v, err := c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(bucket)})
	return err == nil && v.Status != ""
}

// emptySince extracts the start day from the ID of the enabled emptying
// rule ("" when none): a rule disabled in the lifecycle settings deletes
// nothing.
func emptySince(rules []LifecycleRule) string {
	for _, r := range rules {
		if r.Enabled && IsEmptyRule(r.ID) && !strings.HasSuffix(r.ID, markersSuffix) {
			return strings.TrimPrefix(r.ID, EmptyRulePrefix)
		}
	}
	return ""
}

func withoutEmptyRules(rules []LifecycleRule) []LifecycleRule {
	out := make([]LifecycleRule, 0, len(rules))
	for _, r := range rules {
		if !IsEmptyRule(r.ID) {
			out = append(out, r)
		}
	}
	return out
}

func isKind(err error, kinds ...string) bool {
	var e *rpc.Error
	return errors.As(err, &e) && e.Data != nil && slices.Contains(kinds, e.Data.Kind)
}
