package s3x

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/document"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

func storedRules() []types.LifecycleRule {
	date := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	return []types.LifecycleRule{
		{ // prefix + object size, expires after 30 days, moves to IA
			ID: aws.String("big-logs"), Status: types.ExpirationStatusEnabled,
			Filter: &types.LifecycleRuleFilter{And: &types.LifecycleRuleAndOperator{
				Prefix: aws.String("logs/"), ObjectSizeGreaterThan: aws.Int64(1 << 20),
			}},
			Expiration:  &types.LifecycleExpiration{Days: aws.Int32(30)},
			Transitions: []types.Transition{{Days: aws.Int32(7), StorageClass: types.TransitionStorageClassStandardIa}},
		},
		{ // date-based expiration only
			ID: aws.String("tmp-date"), Status: types.ExpirationStatusEnabled,
			Filter:     &types.LifecycleRuleFilter{Prefix: aws.String("tmp/")},
			Expiration: &types.LifecycleExpiration{Date: &date},
		},
		{ // size condition alone in the filter, noncurrent transition
			ID: aws.String("small"), Status: types.ExpirationStatusDisabled,
			Filter:                      &types.LifecycleRuleFilter{ObjectSizeLessThan: aws.Int64(100)},
			NoncurrentVersionExpiration: &types.NoncurrentVersionExpiration{NoncurrentDays: aws.Int32(3)},
			NoncurrentVersionTransitions: []types.NoncurrentVersionTransition{
				{NoncurrentDays: aws.Int32(1), StorageClass: types.TransitionStorageClassGlacier},
			},
		},
	}
}

func TestLifecycleViewListsExtras(t *testing.T) {
	stored := storedRules()
	tests := []struct {
		giveRule  types.LifecycleRule
		wantExtra []string
	}{
		{stored[0], []string{ExtraObjectSize, ExtraTransitions}},
		{stored[1], []string{ExtraExpirationDate}},
		{stored[2], []string{ExtraObjectSize, ExtraNoncurrentTransitions}},
	}
	for _, tt := range tests {
		t.Run(aws.ToString(tt.giveRule.ID), func(t *testing.T) {
			got := toView(tt.giveRule).Extra
			if diff := cmp.Diff(tt.wantExtra, got); diff != "" {
				t.Errorf("toView().Extra mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// Saving the editor's view unchanged must store the same rules.
func TestMergeRoundTripKeepsStoredRules(t *testing.T) {
	stored := storedRules()
	var views []LifecycleRule
	for _, r := range stored {
		views = append(views, toView(r))
	}
	if err := ValidateRules(views, s3kind.Default{}.LifecycleLimits()); err != nil {
		t.Fatalf("ValidateRules(): %v", err)
	}
	out, err := mergeRules(views, stored)
	if err != nil {
		t.Fatalf("mergeRules(): %v", err)
	}
	for i := range stored {
		if diff := cmp.Diff(stored[i], out[i], ignoreNoSerde); diff != "" {
			t.Errorf("mergeRules() changed rule %s (-want +got):\n%s", *stored[i].ID, diff)
		}
	}
}

func TestMergeEditKeepsUnknownFields(t *testing.T) {
	stored := storedRules()
	v := toView(stored[0])
	v.ExpirationDays = 60
	v.Prefix = "archive/"
	v.Tags = map[string]string{"team": "ops"}
	out, err := mergeRules([]LifecycleRule{v}, stored)
	if err != nil {
		t.Fatalf("mergeRules(): %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("mergeRules() returned %d rules, want 1: removed rules stay removed", len(out))
	}
	got := out[0]
	and := got.Filter.And
	if and == nil {
		t.Fatalf("mergeRules() filter = %+v, want an And operator", got.Filter)
	}
	if p := aws.ToString(and.Prefix); p != "archive/" {
		t.Errorf("mergeRules() filter prefix = %q, want %q", p, "archive/")
	}
	if gt := aws.ToInt64(and.ObjectSizeGreaterThan); gt != 1<<20 {
		t.Errorf("mergeRules() filter ObjectSizeGreaterThan = %d, want %d", gt, 1<<20)
	}
	if len(and.Tags) != 1 || aws.ToString(and.Tags[0].Key) != "team" {
		t.Errorf("mergeRules() filter tags = %+v, want the tag team", and.Tags)
	}
	if days := aws.ToInt32(got.Expiration.Days); days != 60 {
		t.Errorf("mergeRules() expiration days = %d, want 60", days)
	}
	if len(got.Transitions) != 1 {
		t.Errorf("mergeRules() transitions = %+v, want the stored one", got.Transitions)
	}

	// an editor expiration replaces the stored date; without one the date stays
	d := toView(stored[1])
	if out, _ := mergeRules([]LifecycleRule{d}, stored); out[0].Expiration.Date == nil {
		t.Errorf("mergeRules(date rule) expiration = %+v, want the stored date", out[0].Expiration)
	}
	d.ExpirationDays = 5
	out, _ = mergeRules([]LifecycleRule{d}, stored)
	if out[0].Expiration.Date != nil || aws.ToInt32(out[0].Expiration.Days) != 5 {
		t.Errorf("mergeRules(date rule, 5 days) expiration = %+v, want 5 days and no date",
			out[0].Expiration)
	}
}

func TestMergeNoAction(t *testing.T) {
	// a rule whose only action is a stored date or transition is valid
	stored := storedRules()
	if _, err := mergeRules([]LifecycleRule{toView(stored[1])}, stored); err != nil {
		t.Errorf("mergeRules(date-only rule): %v", err)
	}
	_, err := mergeRules([]LifecycleRule{{ID: "new", Enabled: true, Prefix: "x/"}}, stored)
	if got, want := kindDetail(err), "validation:rules[0]:ruleNoAction"; got != want {
		t.Errorf("mergeRules(new rule without action) = %q, want %q (%v)", got, want, err)
	}
}

func TestValidateRulesCodes(t *testing.T) {
	lim := s3kind.LifecycleLimits{
		MaxDays: 100, MaxNewerVersions: 3, TagFilters: true, Noncurrent: true, AbortIncomplete: true,
	}
	ok := LifecycleRule{ID: "ok", ExpirationDays: 1}
	tests := []struct {
		name string
		give LifecycleRule
		want string // kind:field:detail of the second rule
	}{
		{"valid", LifecycleRule{ID: "b", NoncurrentDays: 100, NoncurrentNewerVersions: 3}, ":"},
		{"no ID", LifecycleRule{ExpirationDays: 1}, "validation:rules[1].id:ruleIdRequired"},
		{"ID used twice", ok, "validation:rules[1].id:ruleIdDuplicate"},
		{"negative", LifecycleRule{ID: "b", NoncurrentDays: -1},
			"validation:rules[1].noncurrentDays:ruleNegativeDays"},
		{"too many days", LifecycleRule{ID: "b", AbortIncompleteDays: 101},
			"validation:rules[1].abortIncompleteDays:ruleTooManyDays"},
		{"too many versions", LifecycleRule{ID: "b", NoncurrentDays: 1, NoncurrentNewerVersions: 4},
			"validation:rules[1].noncurrentNewerVersions:ruleTooManyNewerVersions"},
		{"expiration and markers", LifecycleRule{ID: "b", ExpirationDays: 1, ExpiredDeleteMarker: true},
			"validation:rules[1].expiredDeleteMarker:ruleExpirationWithMarkers"},
		{"newer without days", LifecycleRule{ID: "b", NoncurrentNewerVersions: 1},
			"validation:rules[1].noncurrentNewerVersions:ruleNewerNeedsNoncurrent"},
		{"abort by tags", LifecycleRule{ID: "b", AbortIncompleteDays: 1, Tags: map[string]string{"k": "v"}},
			"validation:rules[1].abortIncompleteDays:ruleAbortWithTags"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRules([]LifecycleRule{ok, tt.give}, lim)
			got := ":"
			if err != nil {
				got = kindDetail(err)
			}
			if got != tt.want {
				t.Errorf("ValidateRules(ok, %+v) = %q, want %q (%v)", tt.give, got, tt.want, err)
			}
		})
	}
}

func TestCheckRule(t *testing.T) {
	lim := s3kind.Default{}.LifecycleLimits()
	tests := []struct {
		name string
		give LifecycleRule
		want string
	}{
		{"action", LifecycleRule{ID: "a", ExpiredDeleteMarker: true}, ""},
		{"no action", LifecycleRule{ID: "a"}, "validation::ruleNoAction"},
		{"stored date", LifecycleRule{ID: "a", Extra: []string{ExtraExpirationDate}}, ""},
		{"size filter only", LifecycleRule{ID: "a", Extra: []string{ExtraObjectSize}},
			"validation::ruleNoAction"},
		{"combined", LifecycleRule{ID: "a", ExpirationDays: 2, ExpiredDeleteMarker: true},
			"validation:expiredDeleteMarker:ruleExpirationWithMarkers"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := kindDetail(CheckRule(tt.give, lim)); got != tt.want {
				t.Errorf("CheckRule(%+v) = %q, want %q", tt.give, got, tt.want)
			}
		})
	}
}

func TestCheckRuleAbortIncomplete(t *testing.T) {
	noAbort := s3kind.Default{}.LifecycleLimits()
	noAbort.AbortIncomplete = false
	tests := []struct {
		name string
		give LifecycleRule
		lim  s3kind.LifecycleLimits
		want string
	}{
		{"allowed", LifecycleRule{ID: "a", AbortIncompleteDays: 1}, s3kind.Default{}.LifecycleLimits(), ""},
		{"refused", LifecycleRule{ID: "a", AbortIncompleteDays: 1}, noAbort,
			"validation:abortIncompleteDays:ruleAbortUnsupported"},
		{"refused with expiration", LifecycleRule{ID: "a", ExpirationDays: 1, AbortIncompleteDays: 1}, noAbort,
			"validation:abortIncompleteDays:ruleAbortUnsupported"},
		{"without the action", LifecycleRule{ID: "a", ExpirationDays: 1}, noAbort, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := kindDetail(CheckRule(tt.give, tt.lim)); got != tt.want {
				t.Errorf("CheckRule(%+v) = %q, want %q", tt.give, got, tt.want)
			}
		})
	}
}

func TestEmptyingRulesAreManaged(t *testing.T) {
	tests := []struct {
		giveID string
		want   string
	}{
		{"octobucket-empty-2026-11-19", ManagedEmpty},
		{"octobucket-empty-2026-11-19-markers", ManagedEmpty},
		{"tmp", ""},
	}
	for _, tt := range tests {
		if got := toView(types.LifecycleRule{ID: aws.String(tt.giveID)}).Managed; got != tt.want {
			t.Errorf("toView(%s).Managed = %q, want %q", tt.giveID, got, tt.want)
		}
	}
	rules := []LifecycleRule{{ID: "octobucket-empty-2026-11-19-markers", Enabled: true},
		{ID: "octobucket-empty-2026-11-19", Enabled: true}}
	if got := emptySince(rules); got != "2026-11-19" {
		t.Errorf("emptySince(%+v) = %q, want %q", rules, got, "2026-11-19")
	}
	rules[1].Enabled = false
	if got := emptySince(rules); got != "" {
		t.Errorf("emptySince(%+v) = %q, want none: the disabled rule deletes nothing", rules, got)
	}
}

func TestEmptyExpected(t *testing.T) {
	tests := []struct {
		giveSince     string
		giveVersioned bool
		want          string
	}{
		{"2026-11-19", false, "2026-11-22"},
		{"2026-11-19", true, "2026-11-24"},
		{"2026-12-30", false, "2027-01-02"},
		{"", false, ""},
		{"garbage", true, ""},
	}
	for _, tt := range tests {
		if got := EmptyExpected(tt.giveSince, tt.giveVersioned); got != tt.want {
			t.Errorf("EmptyExpected(%q, %v) = %q, want %q", tt.giveSince, tt.giveVersioned, got, tt.want)
		}
	}
}

func TestBuildFilter(t *testing.T) {
	gt := aws.Int64(10)
	tests := []struct {
		name       string
		givePrefix string
		giveTags   map[string]string
		giveGT     *int64
		want       *types.LifecycleRuleFilter
	}{
		{
			name: "empty",
			want: &types.LifecycleRuleFilter{Prefix: aws.String("")},
		},
		{
			name:       "prefix",
			givePrefix: "a/",
			want:       &types.LifecycleRuleFilter{Prefix: aws.String("a/")},
		},
		{
			name:     "one tag",
			giveTags: map[string]string{"k": "v"},
			want: &types.LifecycleRuleFilter{
				Tag: &types.Tag{Key: aws.String("k"), Value: aws.String("v")},
			},
		},
		{
			name:   "size only",
			giveGT: gt,
			want:   &types.LifecycleRuleFilter{ObjectSizeGreaterThan: gt},
		},
		{
			name:       "prefix and size",
			givePrefix: "a/",
			giveGT:     gt,
			want: &types.LifecycleRuleFilter{And: &types.LifecycleRuleAndOperator{
				Prefix: aws.String("a/"), ObjectSizeGreaterThan: gt,
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildFilter(tt.givePrefix, tt.giveTags, tt.giveGT, nil)
			if diff := cmp.Diff(tt.want, got, ignoreNoSerde); diff != "" {
				t.Errorf("buildFilter() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// ignoreNoSerde skips the unexported marker the AWS SDK embeds in its types.
var ignoreNoSerde = cmpopts.IgnoreTypes(document.NoSerde{})

func kindDetail(err error) string {
	var e *rpc.Error
	if errors.As(err, &e) {
		return e.Kind() + ":" + e.Data.Field + ":" + e.Data.Detail
	}
	return ""
}

func TestValidateRulesLimitedProvider(t *testing.T) {
	lim := s3kind.LifecycleLimits{MaxDays: 100}
	tests := []struct {
		name string
		give LifecycleRule
		want string
	}{
		{"expiration by prefix", LifecycleRule{ID: "b", Prefix: "logs/", ExpirationDays: 1}, ":"},
		{"tags", LifecycleRule{ID: "b", ExpirationDays: 1, Tags: map[string]string{"k": "v"}},
			"validation:rules[0].tags:ruleTagsUnsupported"},
		{"noncurrent", LifecycleRule{ID: "b", NoncurrentDays: 1},
			"validation:rules[0].noncurrentDays:ruleNoncurrentUnsupported"},
		{"markers", LifecycleRule{ID: "b", ExpiredDeleteMarker: true},
			"validation:rules[0].expiredDeleteMarker:ruleNoncurrentUnsupported"},
		{"abort", LifecycleRule{ID: "b", AbortIncompleteDays: 1},
			"validation:rules[0].abortIncompleteDays:ruleAbortUnsupported"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRules([]LifecycleRule{tt.give}, lim)
			got := ":"
			if err != nil {
				got = kindDetail(err)
			}
			if got != tt.want {
				t.Errorf("ValidateRules(%+v) = %q, want %q (%v)", tt.give, got, tt.want, err)
			}
		})
	}
}

func TestRuleIDTooLongHasItsLimit(t *testing.T) {
	lim := s3kind.Default{}.LifecycleLimits()
	err := ValidateRules([]LifecycleRule{{ID: strings.Repeat("r", 256), ExpirationDays: 1}}, lim)
	e := rpc.AsError(err)
	if e.Data == nil || e.Data.Detail != RuleIDTooLong || e.Data.Params["max"] != 255 {
		t.Errorf("ValidateRules(256-character ID) = %v, want %s with max 255", err, RuleIDTooLong)
	}
}

func TestLifecyclePreservesExplicitZeroSize(t *testing.T) {
	for _, f := range []*types.LifecycleRuleFilter{
		{ObjectSizeGreaterThan: aws.Int64(0)},
		{And: &types.LifecycleRuleAndOperator{Prefix: aws.String("photos/"), ObjectSizeGreaterThan: aws.Int64(0)}},
	} {
		stored := types.LifecycleRule{ID: aws.String("expiry"), Filter: f, Expiration: &types.LifecycleExpiration{Days: aws.Int32(1)}}
		view := toView(stored)
		if diff := cmp.Diff([]string{ExtraObjectSize}, view.Extra); diff != "" {
			t.Fatalf("size condition missing from editor view: %s", diff)
		}
		got := mergeRule(view, &stored)
		if diff := cmp.Diff(f, got.Filter, ignoreNoSerde); diff != "" {
			t.Errorf("changed size predicate (-original +saved):\n%s", diff)
		}
	}
}

func TestParseRuleTags(t *testing.T) {
	for _, input := range []string{"env:stage", "=stage", "env=dev\nenv=other", "env=dev\nbroken"} {
		got, err := parseRuleTags(input)
		if got != nil || kindDetail(err) != "validation:tags:ruleInvalidTags" {
			t.Errorf("parseRuleTags(%q) = %v, %v", input, got, err)
		}
	}
	got, err := parseRuleTags("token=a=b\nflag=\n spaced = x \n")
	if err != nil || !cmp.Equal(got, map[string]string{"token": "a=b", "flag": "", " spaced ": " x "}) {
		t.Fatalf("parseRuleTags = %v, %v", got, err)
	}
}
