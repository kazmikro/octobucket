package s3x

import (
	"fmt"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
)

// sizeLimits returns the object size conditions of a filter (nil when unset).
func sizeLimits(f *types.LifecycleRuleFilter) (gt, lt *int64) {
	if f == nil {
		return nil, nil
	}
	gt, lt = f.ObjectSizeGreaterThan, f.ObjectSizeLessThan
	if f.And != nil {
		gt, lt = f.And.ObjectSizeGreaterThan, f.And.ObjectSizeLessThan
	}
	return gt, lt
}

// extraFields lists what a stored rule has beyond the editor's view.
func extraFields(r types.LifecycleRule) []string {
	var extra []string
	if gt, lt := sizeLimits(r.Filter); gt != nil || lt != nil {
		extra = append(extra, ExtraObjectSize)
	}
	if r.Expiration != nil && r.Expiration.Date != nil {
		extra = append(extra, ExtraExpirationDate)
	}
	if len(r.Transitions) > 0 {
		extra = append(extra, ExtraTransitions)
	}
	if len(r.NoncurrentVersionTransitions) > 0 {
		extra = append(extra, ExtraNoncurrentTransitions)
	}
	return extra
}

func toView(r types.LifecycleRule) LifecycleRule {
	lr := LifecycleRule{
		ID:      aws.ToString(r.ID),
		Enabled: r.Status == types.ExpirationStatusEnabled,
		Prefix:  aws.ToString(r.Prefix),
	}
	if f := r.Filter; f != nil {
		if f.Prefix != nil {
			lr.Prefix = aws.ToString(f.Prefix)
		}
		if f.Tag != nil {
			lr.Tags = map[string]string{aws.ToString(f.Tag.Key): aws.ToString(f.Tag.Value)}
		}
		if f.And != nil {
			if f.And.Prefix != nil {
				lr.Prefix = aws.ToString(f.And.Prefix)
			}
			for _, t := range f.And.Tags {
				if lr.Tags == nil {
					lr.Tags = make(map[string]string, len(f.And.Tags))
				}
				lr.Tags[aws.ToString(t.Key)] = aws.ToString(t.Value)
			}
		}
	}
	if e := r.Expiration; e != nil {
		lr.ExpirationDays = aws.ToInt32(e.Days)
		lr.ExpiredDeleteMarker = aws.ToBool(e.ExpiredObjectDeleteMarker)
	}
	if n := r.NoncurrentVersionExpiration; n != nil {
		lr.NoncurrentDays = aws.ToInt32(n.NoncurrentDays)
		lr.NoncurrentNewerVersions = aws.ToInt32(n.NewerNoncurrentVersions)
	}
	if a := r.AbortIncompleteMultipartUpload; a != nil {
		lr.AbortIncompleteDays = aws.ToInt32(a.DaysAfterInitiation)
	}
	lr.Extra = extraFields(r)
	if IsEmptyRule(lr.ID) {
		lr.Managed = ManagedEmpty
	}
	return lr
}

// buildFilter assembles a filter from its conditions. A single condition sits
// directly in the filter; two or more need And.
func buildFilter(
	prefix string, tags map[string]string, gt, lt *int64,
) *types.LifecycleRuleFilter {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	n := len(keys)
	for _, set := range []bool{prefix != "", gt != nil, lt != nil} {
		if set {
			n++
		}
	}
	if n <= 1 {
		switch {
		case len(keys) == 1:
			tag := &types.Tag{Key: aws.String(keys[0]), Value: aws.String(tags[keys[0]])}
			return &types.LifecycleRuleFilter{Tag: tag}
		case gt != nil:
			return &types.LifecycleRuleFilter{ObjectSizeGreaterThan: gt}
		case lt != nil:
			return &types.LifecycleRuleFilter{ObjectSizeLessThan: lt}
		default:
			return &types.LifecycleRuleFilter{Prefix: aws.String(prefix)}
		}
	}
	and := &types.LifecycleRuleAndOperator{ObjectSizeGreaterThan: gt, ObjectSizeLessThan: lt}
	if prefix != "" {
		and.Prefix = aws.String(prefix)
	}
	for _, k := range keys {
		and.Tags = append(and.Tags, types.Tag{Key: aws.String(k), Value: aws.String(tags[k])})
	}
	return &types.LifecycleRuleFilter{And: and}
}

// mergeRule applies the editor's view r to the stored rule raw (nil for a new
// rule). Only what the editor shows changes; object size conditions, an
// expiration date (unless the editor sets another expiration) and
// transitions are kept.
func mergeRule(r LifecycleRule, raw *types.LifecycleRule) types.LifecycleRule {
	var (
		out    types.LifecycleRule
		gt, lt *int64
		date   *time.Time
	)
	if raw != nil {
		out = *raw
		gt, lt = sizeLimits(raw.Filter)
		if raw.Expiration != nil {
			date = raw.Expiration.Date
		}
	}
	out.ID = aws.String(r.ID)
	out.Status = types.ExpirationStatusDisabled
	if r.Enabled {
		out.Status = types.ExpirationStatusEnabled
	}
	out.Prefix = nil // the deprecated top-level prefix moves into the filter
	out.Filter = buildFilter(r.Prefix, r.Tags, gt, lt)
	switch {
	case r.ExpirationDays > 0:
		out.Expiration = &types.LifecycleExpiration{Days: aws.Int32(r.ExpirationDays)}
	case r.ExpiredDeleteMarker:
		out.Expiration = &types.LifecycleExpiration{ExpiredObjectDeleteMarker: aws.Bool(true)}
	case date != nil:
		out.Expiration = &types.LifecycleExpiration{Date: date}
	default:
		out.Expiration = nil
	}
	out.NoncurrentVersionExpiration = nil
	if r.NoncurrentDays > 0 {
		out.NoncurrentVersionExpiration = &types.NoncurrentVersionExpiration{
			NoncurrentDays: aws.Int32(r.NoncurrentDays),
		}
		if r.NoncurrentNewerVersions > 0 {
			out.NoncurrentVersionExpiration.NewerNoncurrentVersions =
				aws.Int32(r.NoncurrentNewerVersions)
		}
	}
	out.AbortIncompleteMultipartUpload = nil
	if r.AbortIncompleteDays > 0 {
		out.AbortIncompleteMultipartUpload = &types.AbortIncompleteMultipartUpload{
			DaysAfterInitiation: aws.Int32(r.AbortIncompleteDays),
		}
	}
	return out
}

func hasAction(r types.LifecycleRule) bool {
	return r.Expiration != nil || r.NoncurrentVersionExpiration != nil ||
		r.AbortIncompleteMultipartUpload != nil ||
		len(r.Transitions) > 0 || len(r.NoncurrentVersionTransitions) > 0
}

// mergeRules builds the configuration to store from the editor's rules and the
// stored ones (matched by ID). Stored rules missing from rules are removed.
func mergeRules(
	rules []LifecycleRule, stored []types.LifecycleRule,
) ([]types.LifecycleRule, error) {
	byID := make(map[string]*types.LifecycleRule, len(stored))
	for i := range stored {
		byID[aws.ToString(stored[i].ID)] = &stored[i]
	}
	out := make([]types.LifecycleRule, 0, len(rules))
	for i, r := range rules {
		m := mergeRule(r, byID[r.ID])
		if !hasAction(m) {
			return nil, rpc.Problemf(fmt.Sprintf("rules[%d]", i), RuleNoAction,
				"rule %q has no action", r.ID)
		}
		out = append(out, m)
	}
	return out, nil
}
