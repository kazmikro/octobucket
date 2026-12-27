//go:build integration

package itest

import (
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
)

func (v fixture) lockedPut(t *testing.T, key string, mode types.ObjectLockMode, until time.Time) string {
	t.Helper()
	out, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(v.bucket), Key: aws.String(key), Body: strings.NewReader(key),
		ObjectLockMode: mode, ObjectLockRetainUntilDate: aws.Time(until),
	})
	if err != nil {
		t.Fatalf("PutObject(%s): %v", key, err)
	}
	return aws.ToString(out.VersionId)
}

func TestObjectLock_GovernanceBypass(t *testing.T) {
	v := newFixture(t, BucketOptions{ObjectLock: true})
	id := v.lockedPut(t, "g.txt", types.ObjectLockModeGovernance, time.Now().Add(time.Hour))
	var r retention
	err := v.call(t, "object.getRetention", map[string]any{"key": "g.txt", "versionId": id}, &r)
	if err != nil {
		t.Fatalf("object.getRetention(g.txt): %v", err)
	}
	if r.Mode != "GOVERNANCE" || r.RetainUntil == nil || r.DeleteBlocked != "governanceRetention" {
		t.Fatalf("object.getRetention(g.txt) = %+v, want GOVERNANCE with a retain-until date, "+
			"blocking deletion", r)
	}
	expectDetail(t, "object.deleteVersion(g.txt)",
		v.call(t, "object.deleteVersion", map[string]any{"key": "g.txt", "versionId": id}, nil),
		rpc.KindLocked, "governanceRetention")
	if err := v.call(t, "object.deleteVersionBypass", map[string]any{"key": "g.txt", "versionId": id}, nil); err != nil {
		t.Fatalf("object.deleteVersionBypass(g.txt): %v", err)
	}
	if h := v.history(t, "g.txt"); len(h) != 0 {
		t.Fatalf("object.listVersions(g.txt) after bypass delete = %+v, want none", h)
	}
	// shortening governance retention needs bypass too
	id = v.lockedPut(t, "g2.txt", types.ObjectLockModeGovernance, time.Now().Add(2*time.Hour))
	shorter := time.Now().Add(30 * time.Minute)
	shorten := map[string]any{"key": "g2.txt", "versionId": id, "mode": "GOVERNANCE", "retainUntil": shorter}
	expectKind(t, "object.putRetention(shorter)", v.call(t, "object.putRetention", shorten, nil),
		rpc.KindLocked)
	shorten["bypassGovernance"] = true
	if err := v.call(t, "object.putRetention", shorten, nil); err != nil {
		t.Fatalf("object.putRetention(shorter, bypassGovernance): %v", err)
	}
}

func TestObjectLock_ComplianceRetention(t *testing.T) {
	v := newFixture(t, BucketOptions{ObjectLock: true})
	until := time.Now().Add(4 * time.Second)
	id := v.lockedPut(t, "c.txt", types.ObjectLockModeCompliance, until)
	expectDetail(t, "object.deleteVersionBypass(c.txt)",
		v.call(t, "object.deleteVersionBypass", map[string]any{"key": "c.txt", "versionId": id}, nil),
		rpc.KindLocked, "complianceRetention")
	expectKind(t, "object.putRetention(shorter, bypassGovernance)",
		v.call(t, "object.putRetention", map[string]any{"key": "c.txt", "versionId": id, "mode": "COMPLIANCE",
			"retainUntil": until.Add(-2 * time.Second), "bypassGovernance": true}, nil),
		rpc.KindLocked)
	longer := until.Add(2 * time.Second)
	extend := map[string]any{"key": "c.txt", "versionId": id, "mode": "COMPLIANCE", "retainUntil": longer}
	// It cannot be undone: only the change the user confirmed is put.
	expectDetail(t, "object.putRetention(longer, unconfirmed)", v.call(t, "object.putRetention", extend, nil),
		rpc.KindValidation, "retentionNeedsConfirmation")
	var confirm retentionPlan
	if err := v.call(t, "object.checkRetention", extend, &confirm); err != nil {
		t.Fatalf("object.checkRetention(longer): %v", err)
	}
	if !confirm.RequiresConfirmation || confirm.Confirmation == nil {
		t.Fatalf("object.checkRetention(longer) = %+v, want a confirmation", confirm)
	}
	other := map[string]any{"key": "c.txt", "versionId": id, "mode": "COMPLIANCE",
		"retainUntil": longer.Add(time.Hour), "confirmation": confirm.Confirmation}
	expectDetail(t, "object.putRetention(another date)", v.call(t, "object.putRetention", other, nil),
		rpc.KindValidation, "retentionConfirmationMismatch")
	extend["confirmation"] = confirm.Confirmation
	if err := v.call(t, "object.putRetention", extend, nil); err != nil {
		t.Fatalf("object.putRetention(longer, confirmed): %v", err)
	}
	var got retention
	if err := v.call(t, "object.getRetention", map[string]any{"key": "c.txt", "versionId": id}, &got); err != nil {
		t.Fatalf("object.getRetention(c.txt): %v", err)
	}
	if got.RetainUntil == nil || got.RetainUntil.Before(longer.Truncate(time.Second)) {
		t.Errorf("object.getRetention(c.txt) = %+v, want until %v", got, longer)
	}
	// What the retention forbids is the backend's answer before any request
	// to change it, and the same refusal when the change is sent anyway.
	var plan retentionPlan
	shorter := map[string]any{"key": "c.txt", "versionId": id, "mode": "COMPLIANCE",
		"retainUntil": until.Add(-time.Second), "bypassGovernance": true}
	if err := v.call(t, "object.checkRetention", shorter, &plan); err != nil {
		t.Fatalf("object.checkRetention(shorter): %v", err)
	}
	if plan.Reason != "retentionCannotShorten" || !plan.RequiresConfirmation ||
		len(plan.Modes) != 1 || plan.Modes[0] != "COMPLIANCE" {
		t.Errorf("object.checkRetention(shorter COMPLIANCE) = %+v, want retentionCannotShorten, "+
			"a confirmation and only COMPLIANCE", plan)
	}
	expectDetail(t, "object.putRetention(shorter COMPLIANCE)", v.call(t, "object.putRetention", shorter, nil),
		rpc.KindLocked, "retentionCannotShorten")
	downgrade := map[string]any{"key": "c.txt", "versionId": id, "mode": "GOVERNANCE", "days": 1}
	plan = retentionPlan{}
	if err := v.call(t, "object.checkRetention", downgrade, &plan); err != nil {
		t.Fatalf("object.checkRetention(GOVERNANCE): %v", err)
	}
	if plan.Reason != "retentionCannotChangeMode" || plan.Field != "mode" {
		t.Errorf("object.checkRetention(COMPLIANCE to GOVERNANCE) = %+v, want retentionCannotChangeMode on mode", plan)
	}
	expectKind(t, "object.putRetention(in the past)",
		v.call(t, "object.putRetention", map[string]any{"key": "c.txt", "versionId": id, "mode": "COMPLIANCE",
			"retainUntil": time.Now().Add(-time.Hour)}, nil),
		rpc.KindValidation)
	// COMPLIANCE retention ends only with the clock: nothing to poll for.
	// The extra second is a margin for the server's clock.
	time.Sleep(time.Until(longer) + time.Second)
	if err := v.call(t, "object.deleteVersion", map[string]any{"key": "c.txt", "versionId": id}, nil); err != nil {
		t.Fatalf("object.deleteVersion(c.txt) after retention ended: %v", err)
	}
}

// A period is counted from the backend's clock: the client sends days,
// hours or years, never a date of its own.
func TestObjectLock_RetentionPeriodByTheBackendsClock(t *testing.T) {
	v := newFixture(t, BucketOptions{ObjectLock: true})
	id := v.put(t, "p.txt", "x")
	ref := func(extra map[string]any) map[string]any {
		p := map[string]any{"key": "p.txt", "versionId": id}
		for k, val := range extra {
			p[k] = val
		}
		return p
	}
	near := func(t *testing.T, call string, got *time.Time, want time.Time) {
		t.Helper()
		if got == nil || got.Sub(want).Abs() > time.Minute {
			t.Errorf("%s retainUntil = %v, want about %v", call, got, want)
		}
	}
	var plan retentionPlan
	if err := v.call(t, "object.checkRetention", ref(map[string]any{"mode": "GOVERNANCE", "years": 1}), &plan); err != nil {
		t.Fatalf("object.checkRetention(1 year): %v", err)
	}
	near(t, "object.checkRetention(1 year)", plan.RetainUntil, time.Now().Add(365*24*time.Hour))
	if plan.Reason != "" || plan.RequiresBypass || plan.RequiresConfirmation || len(plan.Modes) != 2 {
		t.Errorf("object.checkRetention(GOVERNANCE, 1 year) = %+v, want no problem, both modes", plan)
	}

	if err := v.call(t, "object.putRetention", ref(map[string]any{"mode": "GOVERNANCE", "hours": 2}), nil); err != nil {
		t.Fatalf("object.putRetention(2 hours): %v", err)
	}
	var r retention
	if err := v.call(t, "object.getRetention", ref(nil), &r); err != nil {
		t.Fatalf("object.getRetention: %v", err)
	}
	near(t, "object.getRetention after 2 hours", r.RetainUntil, time.Now().Add(2*time.Hour))

	plan = retentionPlan{}
	if err := v.call(t, "object.checkRetention", ref(map[string]any{"mode": "GOVERNANCE", "hours": 1}), &plan); err != nil {
		t.Fatalf("object.checkRetention(1 hour): %v", err)
	}
	if plan.Reason != "retentionNeedsBypass" || !plan.RequiresBypass {
		t.Errorf("object.checkRetention(shorter GOVERNANCE) = %+v, want retentionNeedsBypass", plan)
	}
	expectDetail(t, "object.putRetention(shorter GOVERNANCE)",
		v.call(t, "object.putRetention", ref(map[string]any{"mode": "GOVERNANCE", "hours": 1}), nil),
		rpc.KindLocked, "retentionNeedsBypass")
	expectDetail(t, "object.putRetention(two periods)",
		v.call(t, "object.putRetention", ref(map[string]any{"mode": "GOVERNANCE", "days": 1, "hours": 1}), nil),
		rpc.KindValidation, "retentionPeriodRequired")
	if err := v.call(t, "object.putRetention", ref(map[string]any{"mode": "", "bypassGovernance": true}), nil); err != nil {
		t.Fatalf("object.putRetention(remove, bypassGovernance): %v", err)
	}

	var def retentionPlan
	if err := v.call(t, "bucket.checkObjectLockDefault", map[string]any{"mode": "COMPLIANCE", "years": 2}, &def); err != nil {
		t.Fatalf("bucket.checkObjectLockDefault(2 years): %v", err)
	}
	near(t, "bucket.checkObjectLockDefault(2 years)", def.RetainUntil, time.Now().Add(730*24*time.Hour))
	if def.Days != 730 || def.Years != 2 || !def.RequiresConfirmation || def.Reason != "" {
		t.Errorf("bucket.checkObjectLockDefault(COMPLIANCE, 2 years) = %+v, want 730 days, a confirmation", def)
	}
	def = retentionPlan{}
	if err := v.call(t, "bucket.checkObjectLockDefault", map[string]any{"mode": "GOVERNANCE", "years": 101}, &def); err != nil {
		t.Fatalf("bucket.checkObjectLockDefault(101 years): %v", err)
	}
	if def.Reason != "retentionTooManyYears" || def.Field != "years" || def.Params["max"] != float64(100) {
		t.Errorf("bucket.checkObjectLockDefault(101 years) = %+v, want retentionTooManyYears, max 100", def)
	}
}

func TestObjectLock_LegalHold(t *testing.T) {
	v := newFixture(t, BucketOptions{ObjectLock: true})
	id := v.put(t, "h.txt", "held")
	if err := v.call(t, "object.setLegalHold", map[string]any{"key": "h.txt", "versionId": id, "on": true}, nil); err != nil {
		t.Fatalf("object.setLegalHold(on): %v", err)
	}
	var r retention
	if err := v.call(t, "object.getRetention", map[string]any{"key": "h.txt", "versionId": id}, &r); err != nil {
		t.Fatalf("object.getRetention: %v", err)
	}
	if !r.LegalHold {
		t.Fatalf("object.getRetention(h.txt) = %+v, want legal hold on", r)
	}
	err := v.call(t, "object.deleteVersionBypass", map[string]any{"key": "h.txt", "versionId": id}, nil)
	expectDetail(t, "object.deleteVersionBypass(h.txt)", err, rpc.KindLocked, "legalHold")
	if err := v.call(t, "object.setLegalHold", map[string]any{"key": "h.txt", "versionId": id, "on": false}, nil); err != nil {
		t.Fatalf("object.setLegalHold(off): %v", err)
	}
	if err := v.call(t, "object.deleteVersion", map[string]any{"key": "h.txt", "versionId": id}, nil); err != nil {
		t.Fatalf("object.deleteVersion(h.txt) after the hold is off: %v", err)
	}
}

func TestObjectLock_DefaultRetention(t *testing.T) {
	v := newFixture(t, BucketOptions{ObjectLock: true})
	var cfg objectLockConfig
	if err := v.call(t, "bucket.getObjectLock", nil, &cfg); err != nil {
		t.Fatalf("bucket.getObjectLock: %v", err)
	}
	if !cfg.Enabled || cfg.Mode != "" {
		t.Fatalf("bucket.getObjectLock() = %+v, want enabled without a default", cfg)
	}
	if err := v.call(t, "bucket.setObjectLockDefault", map[string]any{"mode": "GOVERNANCE", "days": 2}, nil); err != nil {
		t.Fatalf("bucket.setObjectLockDefault(GOVERNANCE, 2 days): %v", err)
	}
	if err := v.call(t, "bucket.getObjectLock", nil, &cfg); err != nil {
		t.Fatalf("bucket.getObjectLock: %v", err)
	}
	if cfg.Mode != "GOVERNANCE" || cfg.Days != 2 {
		t.Fatalf("bucket.getObjectLock() = %+v, want GOVERNANCE for 2 days", cfg)
	}
	id := v.put(t, "auto.txt", "x")
	var h objectHead
	if err := v.call(t, "object.head", map[string]any{"key": "auto.txt", "versionId": id}, &h); err != nil {
		t.Fatalf("object.head(auto.txt): %v", err)
	}
	if h.LockMode != "GOVERNANCE" || h.RetainUntil == nil || h.RetainUntil.Before(time.Now().Add(47*time.Hour)) {
		t.Errorf("object.head(auto.txt) = %+v, want GOVERNANCE retention for 2 days", h)
	}
	err := v.call(t, "bucket.setObjectLockDefault", map[string]any{"mode": "GOVERNANCE", "days": 1, "years": 1}, nil)
	expectKind(t, "bucket.setObjectLockDefault(days and years)", err, rpc.KindValidation)
	expectKind(t, "bucket.setObjectLockDefault(FOREVER)",
		v.call(t, "bucket.setObjectLockDefault", map[string]any{"mode": "FOREVER", "days": 1}, nil),
		rpc.KindValidation)
	if err := v.call(t, "bucket.setObjectLockDefault", map[string]any{"mode": ""}, nil); err != nil {
		t.Fatalf("bucket.setObjectLockDefault(no mode): %v", err)
	}
	cfg.Mode = "x"
	if err := v.call(t, "bucket.getObjectLock", nil, &cfg); err != nil {
		t.Fatalf("bucket.getObjectLock: %v", err)
	}
	if cfg.Mode != "" || !cfg.Enabled {
		t.Fatalf("bucket.getObjectLock() after clearing the default = %+v, want enabled without a default",
			cfg)
	}

	plain := newFixture(t, BucketOptions{Versioning: true})
	err = plain.call(t, "bucket.setObjectLockDefault", map[string]any{"mode": "GOVERNANCE", "days": 1}, nil)
	expectKind(t, "bucket.setObjectLockDefault(bucket without object lock)", err, rpc.KindConflict)
	cfg = objectLockConfig{}
	if err := plain.call(t, "bucket.getObjectLock", nil, &cfg); err != nil {
		t.Fatalf("bucket.getObjectLock(bucket without object lock): %v", err)
	}
	if cfg.Enabled {
		t.Fatalf("bucket.getObjectLock(bucket without object lock) = %+v, want not enabled", cfg)
	}
}

// Retention beyond the S3 limits is refused before any request: COMPLIANCE
// cannot be shortened, so a typo (365 "years") must not reach the server.
func TestObjectLock_RetentionLimits(t *testing.T) {
	v := newFixture(t, BucketOptions{ObjectLock: true})
	tests := []struct {
		name       string
		giveParams map[string]any
	}{
		{"101 years", map[string]any{"mode": "COMPLIANCE", "years": 101}},
		{"36501 days", map[string]any{"mode": "GOVERNANCE", "days": 36501}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expectKind(t, "bucket.setObjectLockDefault",
				v.call(t, "bucket.setObjectLockDefault", tt.giveParams, nil), rpc.KindValidation)
		})
	}
	var cfg objectLockConfig
	if err := v.call(t, "bucket.getObjectLock", nil, &cfg); err != nil {
		t.Fatalf("bucket.getObjectLock: %v", err)
	}
	if cfg.Mode != "" {
		t.Fatalf("bucket.getObjectLock() = %+v, want no default after refused ones", cfg)
	}
	// the limits themselves are accepted (GOVERNANCE: removable again)
	if err := v.call(t, "bucket.setObjectLockDefault", map[string]any{"mode": "GOVERNANCE", "years": 100}, nil); err != nil {
		t.Fatalf("bucket.setObjectLockDefault(100 years): %v", err)
	}
	if err := v.call(t, "bucket.setObjectLockDefault", map[string]any{"mode": ""}, nil); err != nil {
		t.Fatalf("bucket.setObjectLockDefault(no mode): %v", err)
	}

	id := v.put(t, "r.txt", "x")
	expectKind(t, "object.putRetention(101 years)",
		v.call(t, "object.putRetention", map[string]any{"key": "r.txt", "versionId": id, "mode": "COMPLIANCE",
			"retainUntil": time.Now().AddDate(101, 0, 0)}, nil),
		rpc.KindValidation)
}
