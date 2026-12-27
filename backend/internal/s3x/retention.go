package s3x

import (
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// Problems of a retention change, of a version (object.checkRetention,
// object.putRetention) or of a bucket's default (bucket.checkObjectLockDefault,
// bucket.setObjectLockDefault).
const (
	RetentionModeUnknown = "retentionModeUnknown"
	// RetentionPeriodRequired: not exactly one positive period (or date).
	RetentionPeriodRequired = "retentionPeriodRequired"
	RetentionNotFuture      = "retentionNotFuture"
	// RetentionTooLong has params {maxYears}.
	RetentionTooLong = "retentionTooLong"
	// RetentionTooManyDays and RetentionTooManyYears have params {max}.
	RetentionTooManyDays  = "retentionTooManyDays"
	RetentionTooManyYears = "retentionTooManyYears"
	// The refusals of the retention a version has (kind locked).
	RetentionCannotShorten    = "retentionCannotShorten"
	RetentionCannotChangeMode = "retentionCannotChangeMode"
	RetentionNeedsBypass      = "retentionNeedsBypass"
	// The refusals of a change nobody can undo without the confirmation of
	// exactly this change (object.putRetention, field confirmation).
	RetentionNeedsConfirmation    = "retentionNeedsConfirmation"
	RetentionConfirmationMismatch = "retentionConfirmationMismatch"
)

func RetentionProblems() []string {
	return []string{
		RetentionModeUnknown, RetentionPeriodRequired, RetentionNotFuture, RetentionTooLong,
		RetentionTooManyDays, RetentionTooManyYears, RetentionCannotShorten,
		RetentionCannotChangeMode, RetentionNeedsBypass, RetentionNeedsConfirmation,
		RetentionConfirmationMismatch,
	}
}

// Periods are counted as S3 counts the default retention of a bucket: a day
// is 24 hours and a year 365 days (no calendar, no leap days), from the
// backend's clock. Dates are added in UTC days, never as a time.Duration,
// which overflows after 292 years.
const (
	retentionDay  = 24 * time.Hour
	retentionYear = 365 * retentionDay
	yearDays      = 365
	// confirmationWindow is how long a confirmation of object.checkRetention
	// is taken by object.putRetention: a period counted from now gives a
	// date later than the confirmed one by the time in between.
	confirmationWindow = 15 * time.Minute
)

// RetentionPeriod is how long a retention lasts from now: one of the
// numbers, or a date.
type RetentionPeriod struct {
	Days  int32      `json:"days,omitempty"`
	Hours int32      `json:"hours,omitempty"`
	Years int32      `json:"years,omitempty"`
	Until *time.Time `json:"retainUntil,omitempty"`
}

// until is the end of the period started at now; false unless exactly one
// part is given and positive.
func (p RetentionPeriod) until(now time.Time) (time.Time, bool) {
	now = now.UTC()
	var (
		set int
		end time.Time
	)
	for _, part := range []struct {
		n    int32
		days int
		rest time.Duration
	}{
		{p.Days, int(p.Days), 0},
		{p.Hours, int(p.Hours / 24), time.Duration(p.Hours%24) * time.Hour},
		{p.Years, int(p.Years) * yearDays, 0},
	} {
		if part.n < 0 {
			return time.Time{}, false
		}
		if part.n > 0 {
			set++
			end = now.AddDate(0, 0, part.days).Add(part.rest)
		}
	}
	if p.Until != nil {
		set++
		end = *p.Until
	}
	return end.UTC(), set == 1
}

// RetentionPlan is what a retention change does and needs. RetainUntil is
// the date it sets (by the backend's clock; none when it removes the
// retention); Modes the modes the version may be given; RequiresBypass:
// the change overrides a retention that only a bypass may shorten or
// remove (bypassGovernance); RequiresConfirmation: nobody can undo it
// afterwards, a client has the user confirm it and sends Confirmation (set
// by CheckRetention when nothing refuses the change) back with the change.
type RetentionPlan struct {
	RetainUntil          *time.Time             `json:"retainUntil,omitempty"`
	Modes                []string               `json:"modes"`
	RequiresBypass       bool                   `json:"requiresBypass,omitempty"`
	RequiresConfirmation bool                   `json:"requiresConfirmation,omitempty"`
	Confirmation         *RetentionConfirmation `json:"confirmation,omitempty"`
}

// RetentionConfirmation is the change a user confirmed: object.putRetention
// applies it only to the same inputs, with exactly this date.
type RetentionConfirmation struct {
	Mode        string    `json:"mode"`
	VersionID   string    `json:"versionId"`
	RetainUntil time.Time `json:"retainUntil"`
}

// RetentionChange is a change of the retention of a version: Mode "" removes it.
type RetentionChange struct {
	Mode   string
	Period RetentionPeriod
	// BypassGovernance allows shortening or removing GOVERNANCE retention;
	// COMPLIANCE can only be extended.
	BypassGovernance bool
	// Confirmation is required for a change that RequiresConfirmation.
	Confirmation *RetentionConfirmation
}

// PlanRetention judges a change of the retention a version has (cur) at
// now. The error is the problem, coded: validation for the input, locked
// for what the current retention forbids. object.checkRetention and
// object.putRetention both decide with it.
func PlanRetention(
	cur Retention, ch RetentionChange, lim s3kind.LockLimits, now time.Time,
) (RetentionPlan, error) {
	active := cur.Mode != "" && cur.RetainUntil != nil && cur.RetainUntil.After(now)
	irreversible := active && isCompliance(cur.Mode)
	plan := RetentionPlan{Modes: slices.Clone(lim.Modes)}
	if irreversible {
		plan.Modes = []string{cur.Mode}
	}
	if plan.Modes == nil {
		plan.Modes = []string{}
	}
	var until time.Time
	switch {
	case ch.Mode == "":
	case !slices.Contains(lim.Modes, ch.Mode):
		return plan, rpc.Problemf("mode", RetentionModeUnknown, "mode must be one of %v or empty", lim.Modes)
	default:
		var ok bool
		if until, ok = ch.Period.until(now); !ok {
			return plan, rpc.Problemf("period", RetentionPeriodRequired,
				"give one period: days, hours, years or retainUntil")
		}
		if !until.After(now) {
			return plan, rpc.Problemf("retainUntil", RetentionNotFuture,
				"retain-until date must be in the future")
		}
		if until.After(now.UTC().AddDate(0, 0, int(lim.MaxYears)*yearDays)) {
			return plan, rpc.Problemf("period", RetentionTooLong,
				"retention cannot exceed %d years", lim.MaxYears).
				WithParams(map[string]any{"maxYears": lim.MaxYears})
		}
		plan.RetainUntil = &until
		plan.RequiresConfirmation = isCompliance(ch.Mode)
	}
	if !active {
		return plan, nil
	}
	shortens := ch.Mode == "" || until.Before(*cur.RetainUntil)
	switch {
	case irreversible && ch.Mode != cur.Mode:
		return plan, lockedProblem("mode", RetentionCannotChangeMode,
			"%s retention cannot be changed to another mode or removed", cur.Mode)
	case irreversible && shortens:
		return plan, lockedProblem("period", RetentionCannotShorten,
			"%s retention cannot be shortened", cur.Mode)
	case shortens:
		plan.RequiresBypass = true
		if !ch.BypassGovernance {
			return plan, lockedProblem("bypassGovernance", RetentionNeedsBypass,
				"shortening or removing %s retention needs bypassGovernance", cur.Mode)
		}
	}
	return plan, nil
}

// PlanConfirmedRetention judges a change of the version versionID as
// object.putRetention applies it: as PlanRetention, and a change nobody can
// undo only with the confirmation object.checkRetention gave for the same
// mode, version and period (counted at most confirmationWindow ago, or the
// same date); RetainUntil is then the confirmed date.
func PlanConfirmedRetention(
	cur Retention, versionID string, ch RetentionChange, lim s3kind.LockLimits, now time.Time,
) (RetentionPlan, error) {
	plan, err := PlanRetention(cur, ch, lim, now)
	if err != nil || !plan.RequiresConfirmation {
		return plan, err
	}
	conf := ch.Confirmation
	if conf == nil {
		return plan, rpc.Problemf("confirmation", RetentionNeedsConfirmation,
			"%s retention cannot be undone: confirm the change first", ch.Mode)
	}
	lag := plan.RetainUntil.Sub(conf.RetainUntil)
	sameDate := lag >= 0 && lag <= confirmationWindow
	if ch.Period.Until != nil {
		sameDate = lag == 0
	}
	if conf.Mode != ch.Mode || conf.VersionID != versionID || !sameDate {
		return plan, rpc.Problemf("confirmation", RetentionConfirmationMismatch,
			"the confirmed retention (%s until %s) is not the one requested; check it again",
			conf.Mode, conf.RetainUntil.UTC().Format(time.RFC3339))
	}
	confirmed := ch
	confirmed.Period = RetentionPeriod{Until: &conf.RetainUntil}
	return PlanRetention(cur, confirmed, lim, now)
}

// DefaultPlan is what a bucket's default retention means for an object
// written now: RetainUntil is the date it would get; Days and Years are
// the period in both units (rounded to whole years, at least one, within
// the limits), for a client that switches the unit.
type DefaultPlan struct {
	RetainUntil          *time.Time `json:"retainUntil,omitempty"`
	Days                 int32      `json:"days,omitempty"`
	Years                int32      `json:"years,omitempty"`
	RequiresConfirmation bool       `json:"requiresConfirmation,omitempty"`
}

// PlanLockDefault judges a bucket's default retention as
// bucket.setObjectLockDefault takes it: one of days or years with a mode
// of the provider, or no mode (no default).
func PlanLockDefault(cfg LockConfig, lim s3kind.LockLimits, now time.Time) (DefaultPlan, error) {
	var plan DefaultPlan
	switch {
	case cfg.Mode == "":
		return plan, nil
	case !slices.Contains(lim.Modes, cfg.Mode):
		return plan, rpc.Problemf("mode", RetentionModeUnknown, "mode must be one of %v or empty", lim.Modes)
	case cfg.Days < 0 || cfg.Years < 0 || (cfg.Days > 0) == (cfg.Years > 0):
		return plan, rpc.Problemf("period", RetentionPeriodRequired,
			"set either days or years (one of them, greater than zero)")
	case cfg.Days > lim.MaxDays:
		return plan, rpc.Problemf("days", RetentionTooManyDays,
			"default retention cannot exceed %d days", lim.MaxDays).
			WithParams(map[string]any{"max": lim.MaxDays})
	case cfg.Years > lim.MaxYears:
		return plan, rpc.Problemf("years", RetentionTooManyYears,
			"default retention cannot exceed %d years", lim.MaxYears).
			WithParams(map[string]any{"max": lim.MaxYears})
	}
	length := time.Duration(cfg.Days)*retentionDay + time.Duration(cfg.Years)*retentionYear
	until := now.Add(length).UTC()
	plan.RetainUntil = &until
	plan.Days = min(int32(length/retentionDay), lim.MaxDays)
	years := int32((length + retentionYear/2) / retentionYear)
	plan.Years = min(max(years, 1), lim.MaxYears)
	plan.RequiresConfirmation = isCompliance(cfg.Mode)
	return plan, nil
}

// isCompliance: retention of this mode cannot be shortened or removed by
// anyone, the account owner included.
func isCompliance(mode string) bool {
	return types.ObjectLockRetentionMode(mode) == types.ObjectLockRetentionModeCompliance
}

func lockedProblem(field, code, format string, args ...any) *rpc.Error {
	e := rpc.Errorf(rpc.KindLocked, format, args...)
	e.Data.Detail, e.Data.Field = code, field
	return e
}
