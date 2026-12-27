package s3x

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// LockConfig is a bucket's Object Lock state and default retention.
type LockConfig struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"` // "" | GOVERNANCE | COMPLIANCE
	Days    int32  `json:"days,omitempty"`
	Years   int32  `json:"years,omitempty"`
}

// Retention is an object version's retention and legal hold.
type Retention struct {
	Mode        string     `json:"mode"` // "" | GOVERNANCE | COMPLIANCE
	RetainUntil *time.Time `json:"retainUntil,omitempty"`
	LegalHold   bool       `json:"legalHold"`
	// DeleteBlocked is the Locked* code of what keeps the version from
	// being deleted now, "" when nothing does: an expired retention keeps a
	// mode and a date but no longer holds the version.
	DeleteBlocked string `json:"deleteBlocked,omitempty"`
}

// Why a version is locked: the detail of a KindLocked error.
const (
	LockedGovernance = "governanceRetention"
	LockedCompliance = "complianceRetention"
	LockedLegalHold  = "legalHold"
)

func LockedDetails() []string {
	return []string{LockedGovernance, LockedCompliance, LockedLegalHold}
}

// DetailLockUnknown is the detail of a refused change of a version whose
// lock could not be read; params {message, reason}: the refusal, and why the
// lock could not be read.
const DetailLockUnknown = "lockStateUnknown"

func GetLockConfig(ctx context.Context, c *s3.Client, bucket string) (LockConfig, error) {
	out, err := c.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{
		Bucket: aws.String(bucket),
	})
	if isCode(err, "ObjectLockConfigurationNotFoundError", "ObjectLockConfigurationNotFound",
		"NoSuchObjectLockConfiguration") {
		return LockConfig{}, nil
	}
	if err != nil {
		return LockConfig{}, MapError(err)
	}
	var cfg LockConfig
	if o := out.ObjectLockConfiguration; o != nil {
		cfg.Enabled = o.ObjectLockEnabled == types.ObjectLockEnabledEnabled
		if o.Rule != nil && o.Rule.DefaultRetention != nil {
			d := o.Rule.DefaultRetention
			cfg.Mode = string(d.Mode)
			cfg.Days = aws.ToInt32(d.Days)
			cfg.Years = aws.ToInt32(d.Years)
		}
	}
	return cfg, nil
}

// SetLockDefault sets (mode != "") or clears the default retention. Object
// Lock itself must have been enabled when the bucket was created.
func SetLockDefault(
	ctx context.Context, c *s3.Client, bucket string, cfg LockConfig, lim s3kind.LockLimits,
) error {
	if _, err := PlanLockDefault(cfg, lim, time.Now()); err != nil {
		return err
	}
	in := &s3.PutObjectLockConfigurationInput{
		Bucket: aws.String(bucket),
		ObjectLockConfiguration: &types.ObjectLockConfiguration{
			ObjectLockEnabled: types.ObjectLockEnabledEnabled,
		},
	}
	if cfg.Mode != "" {
		r := &types.DefaultRetention{Mode: types.ObjectLockRetentionMode(cfg.Mode)}
		if cfg.Days > 0 {
			r.Days = aws.Int32(cfg.Days)
		} else {
			r.Years = aws.Int32(cfg.Years)
		}
		in.ObjectLockConfiguration.Rule = &types.ObjectLockRule{DefaultRetention: r}
	}
	cur, err := GetLockConfig(ctx, c, bucket)
	if err != nil {
		return err
	}
	if !cur.Enabled {
		return rpc.Errorf(rpc.KindConflict, "Object Lock is not enabled on this bucket; "+
			"it can only be chosen when the bucket is created")
	}
	_, err = c.PutObjectLockConfiguration(ctx, in)
	return MapError(err)
}

func GetRetention(
	ctx context.Context, c *s3.Client, bucket, key, versionID string,
) (Retention, error) {
	r, err := getRetentionOnly(ctx, c, bucket, key, versionID)
	if err != nil {
		return r, err
	}
	lh := &s3.GetObjectLegalHoldInput{Bucket: aws.String(bucket), Key: aws.String(key)}
	if versionID != "" {
		lh.VersionId = aws.String(versionID)
	}
	hold, err := c.GetObjectLegalHold(ctx, lh)
	switch {
	case err == nil && hold.LegalHold != nil:
		r.LegalHold = hold.LegalHold.Status == types.ObjectLockLegalHoldStatusOn
	case err == nil, isCode(err, "NoSuchObjectLockConfiguration",
		"ObjectLockConfigurationNotFoundError", "InvalidRequest"):
	default:
		return r, MapError(err)
	}
	return r, nil
}

// getRetentionOnly reads the retention of a version without its legal hold.
func getRetentionOnly(
	ctx context.Context, c *s3.Client, bucket, key, versionID string,
) (Retention, error) {
	var r Retention
	in := &s3.GetObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String(key)}
	if versionID != "" {
		in.VersionId = aws.String(versionID)
	}
	out, err := c.GetObjectRetention(ctx, in)
	switch {
	case err == nil && out.Retention != nil:
		r.Mode = string(out.Retention.Mode)
		r.RetainUntil = out.Retention.RetainUntilDate
	case err == nil, isCode(err, "NoSuchObjectLockConfiguration",
		"ObjectLockConfigurationNotFoundError", "InvalidRequest"):
	default:
		return r, MapError(err)
	}
	return r, nil
}

// CheckRetention reads the retention of a version and judges the change
// as PutRetention would.
func CheckRetention(
	ctx context.Context, c *s3.Client, bucket, key, versionID string, ch RetentionChange,
	lim s3kind.LockLimits,
) (RetentionPlan, error) {
	cur, err := getRetentionOnly(ctx, c, bucket, key, versionID)
	if err != nil {
		return RetentionPlan{}, err
	}
	plan, err := PlanRetention(cur, ch, lim, time.Now())
	if err == nil && plan.RequiresConfirmation {
		plan.Confirmation = &RetentionConfirmation{
			Mode: ch.Mode, VersionID: versionID, RetainUntil: *plan.RetainUntil,
		}
	}
	return plan, err
}

// PutRetention changes the retention of a version as CheckRetention judged
// it: the date counted from now, or the confirmed one (PlanConfirmedRetention).
func PutRetention(
	ctx context.Context, c *s3.Client, bucket, key, versionID string, ch RetentionChange,
	lim s3kind.LockLimits,
) error {
	cur, err := getRetentionOnly(ctx, c, bucket, key, versionID)
	if err != nil {
		return err
	}
	plan, err := PlanConfirmedRetention(cur, versionID, ch, lim, time.Now())
	if err != nil {
		return err
	}
	in := &s3.PutObjectRetentionInput{
		Bucket:                    aws.String(bucket),
		Key:                       aws.String(key),
		BypassGovernanceRetention: aws.Bool(ch.BypassGovernance),
		Retention:                 &types.ObjectLockRetention{}, // remove (GOVERNANCE + bypass only)
	}
	if versionID != "" {
		in.VersionId = aws.String(versionID)
	}
	if ch.Mode != "" {
		in.Retention = &types.ObjectLockRetention{
			Mode:            types.ObjectLockRetentionMode(ch.Mode),
			RetainUntilDate: plan.RetainUntil,
		}
	}
	_, err = c.PutObjectRetention(ctx, in)
	if err != nil && (isCode(err, "AccessDenied", "InvalidRequest") || isLockedMsg(err)) {
		return refusal(ctx, c, bucket, key, versionID, err)
	}
	return MapError(err)
}

func SetLegalHold(
	ctx context.Context, c *s3.Client, bucket, key, versionID string, on bool,
) error {
	st := types.ObjectLockLegalHoldStatusOff
	if on {
		st = types.ObjectLockLegalHoldStatusOn
	}
	in := &s3.PutObjectLegalHoldInput{
		Bucket:    aws.String(bucket),
		Key:       aws.String(key),
		LegalHold: &types.ObjectLockLegalHold{Status: st},
	}
	if versionID != "" {
		in.VersionId = aws.String(versionID)
	}
	_, err := c.PutObjectLegalHold(ctx, in)
	return MapError(err)
}

// DeleteVersionBypass deletes a version, bypassing GOVERNANCE retention
// (needs s3:BypassGovernanceRetention; COMPLIANCE and legal hold still win).
func DeleteVersionBypass(ctx context.Context, c *s3.Client, bucket, key, versionID string) error {
	if versionID == "" {
		return rpc.InvalidParamsf("versionId is required")
	}
	_, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket:                    aws.String(bucket),
		Key:                       aws.String(key),
		VersionId:                 aws.String(versionID),
		BypassGovernanceRetention: aws.Bool(true),
	})
	if err == nil {
		return nil
	}
	return refusal(ctx, c, bucket, key, versionID, err)
}

func isLockedMsg(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "worm") || strings.Contains(s, "retention") ||
		strings.Contains(s, "object lock")
}

// LockError returns a KindLocked error, its detail one of LockedDetails, if
// the object or version described by info cannot be deleted at now because
// of a legal hold or retention; nil otherwise.
func LockError(info ObjectInfo, now time.Time) error {
	switch {
	case info.LegalHold:
		e := rpc.Errorf(rpc.KindLocked, "the version is under legal hold")
		e.Data.Detail = LockedLegalHold
		return e
	case info.LockMode != "" && info.RetainUntil != nil && info.RetainUntil.After(now):
		e := rpc.Errorf(rpc.KindLocked, "the version is protected by Object Lock (%s until %s)",
			info.LockMode, info.RetainUntil.UTC().Format(time.RFC3339))
		switch types.ObjectLockMode(info.LockMode) {
		case types.ObjectLockModeGovernance:
			e.Data.Detail = LockedGovernance
		case types.ObjectLockModeCompliance:
			e.Data.Detail = LockedCompliance
		}
		return e
	}
	return nil
}

func (r Retention) deleteBlocked(now time.Time) string {
	err := LockError(ObjectInfo{LockMode: r.Mode, RetainUntil: r.RetainUntil, LegalHold: r.LegalHold}, now)
	if err == nil {
		return ""
	}
	if d := rpc.AsError(err).Data; d != nil {
		return d.Detail
	}
	return ""
}

// refusal explains why the storage refused (err) to change a version.
// Providers refuse locked versions differently (AWS: AccessDenied, MinIO:
// InvalidRequest "WORM protected"), so the version itself is asked: the
// error is its lock (KindLocked) if one protects it, else err, which says
// so when the lock could not be read (DetailLockUnknown) rather than
// passing for "not locked".
func refusal(ctx context.Context, c *s3.Client, bucket, key, versionID string, err error) error {
	locked, probeErr := lockReason(ctx, c, bucket, key, versionID)
	if locked != nil {
		return locked
	}
	mapped := MapError(err)
	var re *rpc.Error
	if probeErr == nil || !errors.As(mapped, &re) {
		return mapped
	}
	probe := rpc.AsError(probeErr).Message
	e := rpc.Errorf(re.Kind(), "%s (whether Object Lock protects the version could not be read: %s)",
		re.Message, probe)
	e.Data.Detail = DetailLockUnknown
	return e.WithParams(map[string]any{"message": re.Message, "reason": probe})
}

// lockReason returns a KindLocked error if the version is under retention
// or legal hold (locked), or why that could not be read (probeErr). It
// reads the retention and legal hold, not a HEAD: those need no customer
// key, which a HEAD of an SSE-C version without it is refused for.
func lockReason(
	ctx context.Context, c *s3.Client, bucket, key, versionID string,
) (locked, probeErr error) {
	r, err := GetRetention(ctx, c, bucket, key, versionID)
	if err != nil {
		if d := rpc.AsError(err).Data; d != nil && (d.Detail == "MethodNotAllowed" || d.Detail == "405") {
			return nil, nil // a delete marker: it has no retention
		}
		return nil, err
	}
	info := ObjectInfo{LockMode: r.Mode, RetainUntil: r.RetainUntil, LegalHold: r.LegalHold}
	return LockError(info, time.Now()), nil
}
