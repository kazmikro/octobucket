package s3x

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

func TestPlanRetention(t *testing.T) {
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	lim := s3kind.Default{}.LockLimits()
	at := func(d time.Duration) *time.Time { u := now.Add(d); return &u }
	governance := Retention{Mode: "GOVERNANCE", RetainUntil: at(48 * time.Hour)}
	compliance := Retention{Mode: "COMPLIANCE", RetainUntil: at(48 * time.Hour)}
	expired := Retention{Mode: "COMPLIANCE", RetainUntil: at(-time.Hour)}
	both := []string{"GOVERNANCE", "COMPLIANCE"}
	tests := []struct {
		name       string
		giveCur    Retention
		giveChange RetentionChange
		wantPlan   RetentionPlan
		wantKind   string
		wantDetail string
		wantField  string
	}{
		{
			name:       "days from the backend's clock",
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Days: 30}},
			wantPlan:   RetentionPlan{RetainUntil: at(30 * 24 * time.Hour), Modes: both},
		},
		{
			name:       "a year is 365 days",
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Years: 1}},
			wantPlan:   RetentionPlan{RetainUntil: at(365 * 24 * time.Hour), Modes: both},
		},
		{
			name:       "hours",
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Hours: 5}},
			wantPlan:   RetentionPlan{RetainUntil: at(5 * time.Hour), Modes: both},
		},
		{
			name:       "an explicit date",
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Until: at(time.Hour)}},
			wantPlan:   RetentionPlan{RetainUntil: at(time.Hour), Modes: both},
		},
		{
			name:       "COMPLIANCE asks for a confirmation",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: RetentionPeriod{Days: 1}},
			wantPlan: RetentionPlan{
				RetainUntil: at(24 * time.Hour), Modes: both, RequiresConfirmation: true,
			},
		},
		{
			name:       "no period",
			giveChange: RetentionChange{Mode: "GOVERNANCE"},
			wantPlan:   RetentionPlan{Modes: both},
			wantKind:   rpc.KindValidation, wantDetail: RetentionPeriodRequired, wantField: "period",
		},
		{
			name:       "two periods",
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Days: 1, Hours: 1}},
			wantPlan:   RetentionPlan{Modes: both},
			wantKind:   rpc.KindValidation, wantDetail: RetentionPeriodRequired, wantField: "period",
		},
		{
			name:       "a date in the past",
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Until: at(-time.Hour)}},
			wantPlan:   RetentionPlan{Modes: both},
			wantKind:   rpc.KindValidation, wantDetail: RetentionNotFuture, wantField: "retainUntil",
		},
		{
			name:       "beyond the longest retention",
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Years: 101}},
			wantPlan:   RetentionPlan{Modes: both},
			wantKind:   rpc.KindValidation, wantDetail: RetentionTooLong, wantField: "period",
		},
		{
			name:       "an unknown mode",
			giveChange: RetentionChange{Mode: "FOREVER", Period: RetentionPeriod{Days: 1}},
			wantPlan:   RetentionPlan{Modes: both},
			wantKind:   rpc.KindValidation, wantDetail: RetentionModeUnknown, wantField: "mode",
		},
		{
			name:       "extending GOVERNANCE",
			giveCur:    governance,
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Days: 3}},
			wantPlan:   RetentionPlan{RetainUntil: at(72 * time.Hour), Modes: both},
		},
		{
			name:       "shortening GOVERNANCE without a bypass",
			giveCur:    governance,
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Days: 1}},
			wantPlan: RetentionPlan{
				RetainUntil: at(24 * time.Hour), Modes: both, RequiresBypass: true,
			},
			wantKind: rpc.KindLocked, wantDetail: RetentionNeedsBypass, wantField: "bypassGovernance",
		},
		{
			name:    "shortening GOVERNANCE with a bypass",
			giveCur: governance,
			giveChange: RetentionChange{
				Mode: "GOVERNANCE", Period: RetentionPeriod{Days: 1}, BypassGovernance: true,
			},
			wantPlan: RetentionPlan{
				RetainUntil: at(24 * time.Hour), Modes: both, RequiresBypass: true,
			},
		},
		{
			name:       "removing GOVERNANCE needs a bypass",
			giveCur:    governance,
			giveChange: RetentionChange{},
			wantPlan:   RetentionPlan{Modes: both, RequiresBypass: true},
			wantKind:   rpc.KindLocked, wantDetail: RetentionNeedsBypass, wantField: "bypassGovernance",
		},
		{
			name:       "extending COMPLIANCE",
			giveCur:    compliance,
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: RetentionPeriod{Days: 3}},
			wantPlan: RetentionPlan{
				RetainUntil: at(72 * time.Hour), Modes: []string{"COMPLIANCE"}, RequiresConfirmation: true,
			},
		},
		{
			name:    "shortening COMPLIANCE, bypass or not",
			giveCur: compliance,
			giveChange: RetentionChange{
				Mode: "COMPLIANCE", Period: RetentionPeriod{Days: 1}, BypassGovernance: true,
			},
			wantPlan: RetentionPlan{
				RetainUntil: at(24 * time.Hour), Modes: []string{"COMPLIANCE"}, RequiresConfirmation: true,
			},
			wantKind: rpc.KindLocked, wantDetail: RetentionCannotShorten, wantField: "period",
		},
		{
			name:       "downgrading COMPLIANCE",
			giveCur:    compliance,
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Days: 3}},
			wantPlan:   RetentionPlan{RetainUntil: at(72 * time.Hour), Modes: []string{"COMPLIANCE"}},
			wantKind:   rpc.KindLocked, wantDetail: RetentionCannotChangeMode, wantField: "mode",
		},
		{
			name:       "an expired retention binds nothing",
			giveCur:    expired,
			giveChange: RetentionChange{Mode: "GOVERNANCE", Period: RetentionPeriod{Hours: 1}},
			wantPlan:   RetentionPlan{RetainUntil: at(time.Hour), Modes: both},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := PlanRetention(tt.giveCur, tt.giveChange, lim, now)
			if diff := cmp.Diff(tt.wantPlan, plan); diff != "" {
				t.Errorf("PlanRetention() plan mismatch (-want +got):\n%s", diff)
			}
			assertProblem(t, err, tt.wantKind, tt.wantDetail, tt.wantField)
		})
	}
}

// COMPLIANCE retention is put only as confirmed: the same mode and version,
// the period the confirmed date was counted from (not 48 days for a check
// of 48 hours), and then exactly the confirmed date.
func TestPlanConfirmedRetention(t *testing.T) {
	checked := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	now := checked.Add(time.Minute)
	lim := s3kind.Default{}.LockLimits()
	hours := func(n int32) RetentionPeriod { return RetentionPeriod{Hours: n} }
	confirmed := func(mode, version string, until time.Time) *RetentionConfirmation {
		return &RetentionConfirmation{Mode: mode, VersionID: version, RetainUntil: until}
	}
	in48h := checked.Add(48 * time.Hour)
	date := checked.Add(72 * time.Hour)
	tests := []struct {
		name        string
		giveVersion string
		giveChange  RetentionChange
		wantUntil   time.Time
		wantDetail  string
	}{
		{
			name:        "as confirmed",
			giveVersion: "v1",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: hours(48),
				Confirmation: confirmed("COMPLIANCE", "v1", in48h)},
			wantUntil: in48h,
		},
		{
			name:        "a date as confirmed",
			giveVersion: "v1",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: RetentionPeriod{Until: &date},
				Confirmation: confirmed("COMPLIANCE", "v1", date)},
			wantUntil: date,
		},
		{
			name:        "GOVERNANCE needs none",
			giveVersion: "v1",
			giveChange:  RetentionChange{Mode: "GOVERNANCE", Period: hours(48)},
			wantUntil:   now.Add(48 * time.Hour),
		},
		{
			name:        "no confirmation",
			giveVersion: "v1",
			giveChange:  RetentionChange{Mode: "COMPLIANCE", Period: hours(48)},
			wantDetail:  RetentionNeedsConfirmation,
		},
		{
			name:        "the unit changed after the confirmation",
			giveVersion: "v1",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: RetentionPeriod{Days: 48},
				Confirmation: confirmed("COMPLIANCE", "v1", in48h)},
			wantDetail: RetentionConfirmationMismatch,
		},
		{
			name:        "the period changed by an hour",
			giveVersion: "v1",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: hours(49),
				Confirmation: confirmed("COMPLIANCE", "v1", in48h)},
			wantDetail: RetentionConfirmationMismatch,
		},
		{
			name:        "a shorter period",
			giveVersion: "v1",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: hours(47),
				Confirmation: confirmed("COMPLIANCE", "v1", in48h)},
			wantDetail: RetentionConfirmationMismatch,
		},
		{
			name:        "another date",
			giveVersion: "v1",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: RetentionPeriod{Until: &date},
				Confirmation: confirmed("COMPLIANCE", "v1", date.Add(time.Second))},
			wantDetail: RetentionConfirmationMismatch,
		},
		{
			name:        "another version",
			giveVersion: "v2",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: hours(48),
				Confirmation: confirmed("COMPLIANCE", "v1", in48h)},
			wantDetail: RetentionConfirmationMismatch,
		},
		{
			name:        "a confirmation of another mode",
			giveVersion: "v1",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: hours(48),
				Confirmation: confirmed("GOVERNANCE", "v1", in48h)},
			wantDetail: RetentionConfirmationMismatch,
		},
		{
			name:        "confirmed too long ago",
			giveVersion: "v1",
			giveChange: RetentionChange{Mode: "COMPLIANCE", Period: hours(48),
				Confirmation: confirmed("COMPLIANCE", "v1", in48h.Add(-confirmationWindow-time.Second))},
			wantDetail: RetentionConfirmationMismatch,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := PlanConfirmedRetention(Retention{}, tt.giveVersion, tt.giveChange, lim, now)
			if tt.wantDetail != "" {
				assertProblem(t, err, rpc.KindValidation, tt.wantDetail, "confirmation")
				return
			}
			assertProblem(t, err, "", "", "")
			if plan.RetainUntil == nil || !plan.RetainUntil.Equal(tt.wantUntil) {
				t.Errorf("PlanConfirmedRetention() RetainUntil = %v, want %v", plan.RetainUntil, tt.wantUntil)
			}
		})
	}
}

func TestPlanLockDefault(t *testing.T) {
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	lim := s3kind.Default{}.LockLimits()
	at := func(d time.Duration) *time.Time { u := now.Add(d); return &u }
	day := 24 * time.Hour
	tests := []struct {
		name       string
		give       LockConfig
		wantPlan   DefaultPlan
		wantDetail string
		wantField  string
	}{
		{name: "no default", give: LockConfig{}},
		{
			name:     "30 days are a year when the unit switches",
			give:     LockConfig{Mode: "GOVERNANCE", Days: 30},
			wantPlan: DefaultPlan{RetainUntil: at(30 * day), Days: 30, Years: 1},
		},
		{
			name:     "two years",
			give:     LockConfig{Mode: "COMPLIANCE", Years: 2},
			wantPlan: DefaultPlan{RetainUntil: at(730 * day), Days: 730, Years: 2, RequiresConfirmation: true},
		},
		{
			name:     "100 years are as many days as allowed",
			give:     LockConfig{Mode: "GOVERNANCE", Years: 100},
			wantPlan: DefaultPlan{RetainUntil: at(36500 * day), Days: 36500, Years: 100},
		},
		{
			name: "days and years", give: LockConfig{Mode: "GOVERNANCE", Days: 1, Years: 1},
			wantDetail: RetentionPeriodRequired, wantField: "period",
		},
		{
			name: "too many days", give: LockConfig{Mode: "GOVERNANCE", Days: 36501},
			wantDetail: RetentionTooManyDays, wantField: "days",
		},
		{
			name: "too many years", give: LockConfig{Mode: "GOVERNANCE", Years: 101},
			wantDetail: RetentionTooManyYears, wantField: "years",
		},
		{
			name: "an unknown mode", give: LockConfig{Mode: "FOREVER", Days: 1},
			wantDetail: RetentionModeUnknown, wantField: "mode",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := PlanLockDefault(tt.give, lim, now)
			if diff := cmp.Diff(tt.wantPlan, plan); diff != "" {
				t.Errorf("PlanLockDefault() plan mismatch (-want +got):\n%s", diff)
			}
			wantKind := ""
			if tt.wantDetail != "" {
				wantKind = rpc.KindValidation
			}
			assertProblem(t, err, wantKind, tt.wantDetail, tt.wantField)
		})
	}
}

func TestPlanRetentionPeriodLimit(t *testing.T) {
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	lim := s3kind.Default{}.LockLimits()
	const maxInt32 = 1<<31 - 1
	tests := []struct {
		name       string
		give       RetentionPeriod
		wantDetail string
		wantField  string
	}{
		{name: "limit in days", give: RetentionPeriod{Days: 36500}},
		{name: "limit in hours", give: RetentionPeriod{Hours: 36500 * 24}},
		{name: "limit in years", give: RetentionPeriod{Years: 100}},
		{name: "a day past the limit", give: RetentionPeriod{Days: 36501}, wantDetail: RetentionTooLong, wantField: "period"},
		{name: "an hour past the limit", give: RetentionPeriod{Hours: 36500*24 + 1}, wantDetail: RetentionTooLong, wantField: "period"},
		{name: "a year past the limit", give: RetentionPeriod{Years: 101}, wantDetail: RetentionTooLong, wantField: "period"},
		{name: "585 years overflow a duration", give: RetentionPeriod{Years: 585}, wantDetail: RetentionTooLong, wantField: "period"},
		{name: "years overflowing a duration twice", give: RetentionPeriod{Years: 1170}, wantDetail: RetentionTooLong, wantField: "period"},
		{name: "most days", give: RetentionPeriod{Days: maxInt32}, wantDetail: RetentionTooLong, wantField: "period"},
		{name: "most hours", give: RetentionPeriod{Hours: maxInt32}, wantDetail: RetentionTooLong, wantField: "period"},
		{name: "most years", give: RetentionPeriod{Years: maxInt32}, wantDetail: RetentionTooLong, wantField: "period"},
		{name: "zero", give: RetentionPeriod{}, wantDetail: RetentionPeriodRequired, wantField: "period"},
		{name: "negative days", give: RetentionPeriod{Days: -1}, wantDetail: RetentionPeriodRequired, wantField: "period"},
		{name: "negative years", give: RetentionPeriod{Years: -maxInt32}, wantDetail: RetentionPeriodRequired, wantField: "period"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := PlanRetention(Retention{}, RetentionChange{Mode: "COMPLIANCE", Period: tt.give}, lim, now)
			if tt.wantDetail == "" {
				assertProblem(t, err, "", "", "")
				if plan.RetainUntil == nil || !plan.RetainUntil.After(now) {
					t.Errorf("PlanRetention() RetainUntil = %v, want after %v", plan.RetainUntil, now)
				}
				return
			}
			assertProblem(t, err, rpc.KindValidation, tt.wantDetail, tt.wantField)
			if plan.RetainUntil != nil {
				t.Errorf("PlanRetention() RetainUntil = %v, want none", plan.RetainUntil)
			}
		})
	}
}

func assertProblem(t *testing.T, err error, kind, detail, field string) {
	t.Helper()
	if kind == "" {
		if err != nil {
			t.Fatalf("error = %v, want none", err)
		}
		return
	}
	e := rpc.AsError(err)
	if e.Kind() != kind || e.Data.Detail != detail || e.Data.Field != field {
		t.Errorf("error = %v (detail %q, field %q), want %s %s on %s",
			err, e.Data.Detail, e.Data.Field, kind, detail, field)
	}
}

func TestRetentionDeleteBlocked(t *testing.T) {
	now := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { u := now.Add(d); return &u }
	tests := []struct {
		name string
		give Retention
		want string
	}{
		{"none", Retention{}, ""},
		{"governance", Retention{Mode: "GOVERNANCE", RetainUntil: at(time.Hour)}, LockedGovernance},
		{"compliance", Retention{Mode: "COMPLIANCE", RetainUntil: at(time.Hour)}, LockedCompliance},
		{"expired", Retention{Mode: "COMPLIANCE", RetainUntil: at(-time.Hour)}, ""},
		{"legal hold wins", Retention{Mode: "COMPLIANCE", RetainUntil: at(time.Hour), LegalHold: true}, LockedLegalHold},
		{"legal hold, expired retention", Retention{Mode: "GOVERNANCE", RetainUntil: at(-time.Hour), LegalHold: true}, LockedLegalHold},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.give.deleteBlocked(now); got != tt.want {
				t.Errorf("deleteBlocked() = %q, want %q", got, tt.want)
			}
		})
	}
}
