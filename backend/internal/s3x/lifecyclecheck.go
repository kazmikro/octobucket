package s3x

import (
	"fmt"
	"slices"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// Problems of a lifecycle rule: the detail of a validation error and the
// reason of bucket.checkLifecycleRule.
const (
	RuleInvalidTags           = "ruleInvalidTags"
	RuleIDRequired            = "ruleIdRequired"
	RuleIDTooLong             = "ruleIdTooLong"
	RuleIDDuplicate           = "ruleIdDuplicate"
	RuleNegativeDays          = "ruleNegativeDays"
	RuleTooManyDays           = "ruleTooManyDays"
	RuleTooManyNewer          = "ruleTooManyNewerVersions"
	RuleExpirationWithMarkers = "ruleExpirationWithMarkers"
	RuleNewerNeedsNoncurrent  = "ruleNewerNeedsNoncurrent"
	RuleAbortWithTags         = "ruleAbortWithTags"
	RuleNoAction              = "ruleNoAction"
	RuleTagsUnsupported       = "ruleTagsUnsupported"
	RuleNoncurrentUnsupported = "ruleNoncurrentUnsupported"
	RuleAbortUnsupported      = "ruleAbortUnsupported"
)

const maxRuleIDLength = 255

func RuleProblems() []string {
	return []string{
		RuleIDRequired, RuleIDTooLong, RuleIDDuplicate, RuleNegativeDays, RuleTooManyDays,
		RuleTooManyNewer, RuleExpirationWithMarkers, RuleNewerNeedsNoncurrent,
		RuleAbortWithTags, RuleNoAction, RuleTagsUnsupported, RuleNoncurrentUnsupported,
		RuleAbortUnsupported, RuleInvalidTags,
	}
}

// parseRuleTags decodes the optional line-based form of the editor. Empty values
// and additional equals signs belong to the value.
func parseRuleTags(text string) (map[string]string, error) {
	tags := make(map[string]string)
	for line := range strings.SplitSeq(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, rpc.Problemf("tags", RuleInvalidTags, "each tag needs a key and an equals sign")
		}
		if _, exists := tags[key]; exists {
			return nil, rpc.Problemf("tags", RuleInvalidTags, "tag keys must be unique")
		}
		tags[key] = value
	}
	return tags, nil
}

// CheckRule checks one rule of the editor as ValidateRules does, and that it
// has an action (a stored setting it lists in Extra counts).
func CheckRule(r LifecycleRule, lim s3kind.LifecycleLimits) error {
	if err := ruleProblem(r, lim, ""); err != nil {
		return err
	}
	extraAction := slices.ContainsFunc(r.Extra, func(x string) bool {
		return x == ExtraExpirationDate || x == ExtraTransitions || x == ExtraNoncurrentTransitions
	})
	if r.ExpirationDays == 0 && !r.ExpiredDeleteMarker && r.NoncurrentDays == 0 &&
		r.AbortIncompleteDays == 0 && !extraAction {
		return rpc.Problemf("", RuleNoAction, "rule %q has no action", r.ID)
	}
	return nil
}

// ValidateRules checks the editor's rule set before anything is sent. Whether
// a rule has an action is checked on the merged rule (preserved settings
// such as an expiration date count).
func ValidateRules(rules []LifecycleRule, lim s3kind.LifecycleLimits) error {
	seen := make(map[string]bool, len(rules))
	for i, r := range rules {
		prefix := fmt.Sprintf("rules[%d].", i)
		if seen[r.ID] {
			return rpc.Problemf(prefix+"id", RuleIDDuplicate, "rule ID %q is used twice", r.ID)
		}
		if err := ruleProblem(r, lim, prefix); err != nil {
			return err
		}
		seen[r.ID] = true
	}
	return nil
}

// ruleProblem checks a rule on its own; fields are named with prefix.
func ruleProblem(r LifecycleRule, lim s3kind.LifecycleLimits, prefix string) error {
	if strings.TrimSpace(r.ID) == "" {
		return rpc.Problemf(prefix+"id", RuleIDRequired, "rule ID is required")
	}
	if len(r.ID) > maxRuleIDLength {
		return rpc.Problemf(prefix+"id", RuleIDTooLong,
			"rule %q: ID is longer than %d characters", r.ID, maxRuleIDLength).
			WithParams(map[string]any{"max": maxRuleIDLength})
	}
	for key := range r.Tags {
		if strings.TrimSpace(key) == "" {
			return rpc.Problemf(prefix+"tags", RuleInvalidTags, "tag keys must not be empty")
		}
	}
	days := []struct {
		field string
		v     int32
	}{
		{"expirationDays", r.ExpirationDays},
		{"noncurrentDays", r.NoncurrentDays},
		{"abortIncompleteDays", r.AbortIncompleteDays},
	}
	for _, d := range days {
		switch {
		case d.v < 0:
			return rpc.Problemf(prefix+d.field, RuleNegativeDays,
				"rule %q: days must not be negative", r.ID)
		case d.v > lim.MaxDays:
			return rpc.Problemf(prefix+d.field, RuleTooManyDays,
				"rule %q: at most %d days", r.ID, lim.MaxDays)
		}
	}
	switch {
	case r.NoncurrentNewerVersions < 0:
		return rpc.Problemf(prefix+"noncurrentNewerVersions", RuleNegativeDays,
			"rule %q: the number of versions must not be negative", r.ID)
	case r.NoncurrentNewerVersions > lim.MaxNewerVersions:
		return rpc.Problemf(prefix+"noncurrentNewerVersions", RuleTooManyNewer,
			"rule %q: at most %d newer versions", r.ID, lim.MaxNewerVersions)
	case r.ExpirationDays > 0 && r.ExpiredDeleteMarker:
		return rpc.Problemf(prefix+"expiredDeleteMarker", RuleExpirationWithMarkers,
			"rule %q: expiring current versions and expired delete markers cannot be combined",
			r.ID)
	case r.NoncurrentNewerVersions > 0 && r.NoncurrentDays == 0:
		return rpc.Problemf(prefix+"noncurrentNewerVersions", RuleNewerNeedsNoncurrent,
			"rule %q: keeping newer versions needs noncurrent days", r.ID)
	case r.AbortIncompleteDays > 0 && !lim.AbortIncomplete:
		return rpc.Problemf(prefix+"abortIncompleteDays", RuleAbortUnsupported,
			"rule %q: this provider cannot abort incomplete uploads", r.ID)
	case r.AbortIncompleteDays > 0 && len(r.Tags) > 0:
		return rpc.Problemf(prefix+"abortIncompleteDays", RuleAbortWithTags,
			"rule %q: aborting uploads cannot be filtered by tags", r.ID)
	case len(r.Tags) > 0 && !lim.TagFilters:
		return rpc.Problemf(prefix+"tags", RuleTagsUnsupported,
			"rule %q: this provider cannot filter rules by tags", r.ID)
	case (r.NoncurrentDays > 0 || r.ExpiredDeleteMarker) && !lim.Noncurrent:
		field := "noncurrentDays"
		if r.NoncurrentDays == 0 {
			field = "expiredDeleteMarker"
		}
		return rpc.Problemf(prefix+field, RuleNoncurrentUnsupported,
			"rule %q: this provider keeps no old versions or delete markers", r.ID)
	}
	return nil
}
