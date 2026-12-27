package s3x

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/s3kind"
)

// LifecycleRule is the UI's view of one lifecycle rule (the common subset of
// what providers support).
type LifecycleRule struct {
	ID      string            `json:"id"`
	Enabled bool              `json:"enabled"`
	Prefix  string            `json:"prefix"`
	Tags    map[string]string `json:"tags,omitempty"`
	// Delete current versions this many days after creation (0 = off).
	ExpirationDays int32 `json:"expirationDays,omitempty"`
	// Remove delete markers that have no versions left.
	ExpiredDeleteMarker bool `json:"expiredDeleteMarker,omitempty"`
	// Permanently delete versions this many days after they became noncurrent.
	NoncurrentDays int32 `json:"noncurrentDays,omitempty"`
	// Keep this many newest noncurrent versions regardless (0 = none).
	NoncurrentNewerVersions int32 `json:"noncurrentNewerVersions,omitempty"`
	// Abort multipart uploads unfinished after this many days.
	AbortIncompleteDays int32 `json:"abortIncompleteDays,omitempty"`
	// Extra lists settings of the stored rule this view does not show
	// (objectSize, expirationDate, transitions, noncurrentTransitions). They
	// are kept when the rule is saved again under the same ID. Output only.
	Extra []string `json:"extra,omitempty"`
	// Managed is set (to ManagedEmpty) for a rule of Octobucket's own, not the
	// user's. Output only.
	Managed string `json:"managed,omitempty"`
}

// ManagedEmpty marks the rules that empty a bucket (ScheduleEmpty).
const ManagedEmpty = "empty"

// Lifecycle is what bucket.getLifecycle answers.
type Lifecycle struct {
	Rules []LifecycleRule `json:"rules"`
	// EmptySince is the day (YYYY-MM-DD, UTC) rules started emptying the
	// bucket, as in BucketInfo.
	EmptySince string `json:"emptySince,omitempty"`
	// EmptyExpected is the day the emptying should be done by (see
	// EmptyExpected).
	EmptyExpected string `json:"emptyExpected,omitempty"`
	// Revision names the stored rules; bucket.putLifecycle saves only over it.
	Revision string `json:"revision"`
}

// SavedLifecycle is what bucket.putLifecycle answers.
type SavedLifecycle struct {
	Warnings []string `json:"warnings"`
	// Revision of the rules as read back ("" when they could not be read).
	Revision string `json:"revision,omitempty"`
}

// Extra setting names (LifecycleRule.Extra).
const (
	ExtraObjectSize            = "objectSize"
	ExtraExpirationDate        = "expirationDate"
	ExtraTransitions           = "transitions"
	ExtraNoncurrentTransitions = "noncurrentTransitions"
)

// GetLifecycle returns the rules; a bucket without configuration has none.
func GetLifecycle(ctx context.Context, c *s3.Client, bucket string) ([]LifecycleRule, error) {
	out, err := getRawLifecycle(ctx, c, bucket)
	if err != nil {
		return nil, err
	}
	return viewsOf(out.Rules), nil
}

func viewsOf(raw []types.LifecycleRule) []LifecycleRule {
	rules := make([]LifecycleRule, 0, len(raw))
	for _, r := range raw {
		rules = append(rules, toView(r))
	}
	return rules
}

// ReadLifecycle returns the rules and whether they empty the bucket.
func ReadLifecycle(ctx context.Context, c *s3.Client, bucket string) (Lifecycle, error) {
	rules, err := GetLifecycle(ctx, c, bucket)
	if err != nil {
		return Lifecycle{}, err
	}
	since := emptySince(rules)
	return Lifecycle{
		Rules: rules, EmptySince: since, EmptyExpected: EmptyExpectedFor(ctx, c, bucket, since),
		Revision: lifecycleRevision(rules),
	}, nil
}

// SaveLifecycle stores the rules over the stored ones of revision base, reads
// them back and reports settings the server silently dropped (providers
// support different subsets).
func SaveLifecycle(
	ctx context.Context, c *s3.Client, q s3kind.Quirks, bucket, base string, rules []LifecycleRule,
) (SavedLifecycle, error) {
	if err := ValidateRules(rules, q.LifecycleLimits()); err != nil {
		return SavedLifecycle{}, err
	}
	check := func(cur []types.LifecycleRule) error {
		return checkRevision(base, lifecycleRevision(viewsOf(cur)), LifecycleChanged,
			"lifecycle rules")
	}
	stored, err := putLifecycle(ctx, c, bucket, rules, check)
	if err != nil {
		return SavedLifecycle{}, err
	}
	warnings := []string{}
	if len(rules) == 0 {
		return SavedLifecycle{Warnings: warnings, Revision: lifecycleRevision(nil)}, nil
	}
	ids := make([]string, 0, len(stored))
	for _, s := range stored {
		ids = append(ids, aws.ToString(s.ID))
	}
	back, err := readBackLifecycle(ctx, c, bucket, ids, q.ReadBackDelays())
	if err != nil {
		// saved; verification is best effort
		return SavedLifecycle{Warnings: warnings}, nil
	}
	got := make(map[string]LifecycleRule, len(back))
	for _, r := range back {
		got[r.ID] = r
	}
	for _, s := range stored {
		want := toView(s)
		r, ok := got[want.ID]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("rule %q was not kept by the server", want.ID))
			continue
		}
		if lost := lostSettings(want, r); len(lost) > 0 {
			warnings = append(warnings, fmt.Sprintf("rule %q: the server ignored %s",
				want.ID, strings.Join(lost, ", ")))
		}
	}
	return SavedLifecycle{Warnings: warnings, Revision: lifecycleRevision(back)}, nil
}

func lostSettings(want, got LifecycleRule) []string {
	var lost []string
	check := func(name string, w, g int32) {
		if w != g {
			lost = append(lost, name)
		}
	}
	check("expirationDays", want.ExpirationDays, got.ExpirationDays)
	check("noncurrentDays", want.NoncurrentDays, got.NoncurrentDays)
	check("noncurrentNewerVersions", want.NoncurrentNewerVersions, got.NoncurrentNewerVersions)
	check("abortIncompleteDays", want.AbortIncompleteDays, got.AbortIncompleteDays)
	if want.ExpiredDeleteMarker != got.ExpiredDeleteMarker {
		lost = append(lost, "expiredDeleteMarker")
	}
	if want.Prefix != got.Prefix {
		lost = append(lost, "prefix")
	}
	if !maps.Equal(want.Tags, got.Tags) {
		lost = append(lost, "tags")
	}
	for _, x := range want.Extra {
		if !slices.Contains(got.Extra, x) {
			lost = append(lost, x)
		}
	}
	return lost
}

// readBackLifecycle reads the rules until all of ids are there or the delays
// run out: a provider may show a written configuration only after a while
// (until then it answers with the old one).
func readBackLifecycle(
	ctx context.Context, c *s3.Client, bucket string, ids []string, delays []time.Duration,
) ([]LifecycleRule, error) {
	back, err := GetLifecycle(ctx, c, bucket)
	for _, d := range delays {
		if err == nil && hasRules(back, ids) {
			break
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
		back, err = GetLifecycle(ctx, c, bucket)
	}
	return back, err
}

func hasRules(rules []LifecycleRule, ids []string) bool {
	for _, id := range ids {
		if !slices.ContainsFunc(rules, func(r LifecycleRule) bool { return r.ID == id }) {
			return false
		}
	}
	return true
}

// PutLifecycle replaces the configuration with rules merged into the stored
// one (see mergeRule) and returns what was sent; an empty rule set deletes it.
// The rules are not validated: they come from SaveLifecycle, which does, or
// from the server itself.
// The stored configuration must be readable: writing without it would drop
// settings the editor does not show.
func PutLifecycle(
	ctx context.Context, c *s3.Client, bucket string, rules []LifecycleRule,
) ([]types.LifecycleRule, error) {
	return putLifecycle(ctx, c, bucket, rules, nil)
}

// putLifecycle is PutLifecycle that lets check refuse the stored rules first
// (nil: no check).
func putLifecycle(
	ctx context.Context, c *s3.Client, bucket string, rules []LifecycleRule,
	check func(stored []types.LifecycleRule) error,
) ([]types.LifecycleRule, error) {
	if len(rules) == 0 && check == nil {
		return nil, DeleteLifecycle(ctx, c, bucket)
	}
	cur, err := getRawLifecycle(ctx, c, bucket)
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(cur.Rules); err != nil {
			return nil, err
		}
	}
	if len(rules) == 0 {
		return nil, DeleteLifecycle(ctx, c, bucket)
	}
	out, err := mergeRules(rules, cur.Rules)
	if err != nil {
		return nil, err
	}
	_, err = c.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{
		Bucket:                             aws.String(bucket),
		LifecycleConfiguration:             &types.BucketLifecycleConfiguration{Rules: out},
		TransitionDefaultMinimumObjectSize: cur.TransitionDefaultMinimumObjectSize,
	})
	return out, MapError(err)
}

func DeleteLifecycle(ctx context.Context, c *s3.Client, bucket string) error {
	_, err := c.DeleteBucketLifecycle(ctx, &s3.DeleteBucketLifecycleInput{
		Bucket: aws.String(bucket),
	})
	if isCode(err, "NoSuchLifecycleConfiguration") {
		return nil
	}
	return MapError(err)
}

// getRawLifecycle reads the stored configuration; none configured is empty.
func getRawLifecycle(
	ctx context.Context, c *s3.Client, bucket string,
) (*s3.GetBucketLifecycleConfigurationOutput, error) {
	out, err := c.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{
		Bucket: aws.String(bucket),
	})
	if isCode(err, "NoSuchLifecycleConfiguration") {
		return &s3.GetBucketLifecycleConfigurationOutput{}, nil
	}
	if err != nil {
		return nil, MapError(err)
	}
	return out, nil
}
