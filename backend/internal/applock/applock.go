// Package applock is the lock of the application: while it is locked the GUI
// hides everything and the backend serves only unlocking (the RPC gate is
// the app's). Unlocking is the platform's check of the user (polkit on
// Linux), behind Authenticator; the settings live in <config>/applock.json.
//
// The lock guards against someone at an unlocked desktop, not against
// processes of the same user: the secrets stay in the system keyring.
package applock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"octobucket/backend/internal/config"
	"octobucket/backend/internal/rpc"
)

// Status says whether a way to unlock (or a trigger) can be used here.
type Status string

const (
	StatusAvailable   Status = "available"
	StatusUnavailable Status = "unavailable"
)

// Availability is the status with the code of why it is unavailable.
type Availability struct {
	Status Status `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// Reasons of an unavailable Availability.
const (
	// ReasonServiceUnavailable: the system service that checks the user
	// cannot be reached (no polkit, or a sandbox without access to it).
	ReasonServiceUnavailable = "lockServiceUnavailable"
	// ReasonNotInstalled: the service runs but does not know the action of
	// Octobucket (the polkit policy file is not installed).
	ReasonNotInstalled = "lockNotInstalled"
	// ReasonScreenWatchUnavailable: the screen lock of the desktop cannot be
	// watched.
	ReasonScreenWatchUnavailable = "lockScreenWatchUnavailable"
)

// Reasons are the codes of Availability.Reason.
func Reasons() []string {
	return []string{ReasonServiceUnavailable, ReasonNotInstalled, ReasonScreenWatchUnavailable}
}

// Available is the Availability of something that can be used.
func Available() Availability { return Availability{Status: StatusAvailable} }

// Unavailable is the Availability of something that cannot, with the reason.
func Unavailable(reason string) Availability {
	return Availability{Status: StatusUnavailable, Reason: reason}
}

// Authenticator checks that the user at the desktop is the owner of the
// session, with the platform's own dialog.
type Authenticator interface {
	Available(ctx context.Context) Availability
	// Authenticate returns nil once the user is checked, ErrDenied when the
	// user dismissed or failed the check, and ErrUnavailable when nothing can
	// ask the user.
	Authenticate(ctx context.Context) error
}

var (
	ErrDenied      = errors.New("the user was not authenticated")
	ErrUnavailable = errors.New("no way to authenticate the user")
)

// Trigger is what locked the application.
type Trigger string

const (
	TriggerManual     Trigger = "manual"
	TriggerScreenLock Trigger = "screenLock"
	TriggerIdle       Trigger = "idle"
	TriggerMinimized  Trigger = "minimized"
)

// Codes of the errors of Lock, for data.detail.
const (
	DetailLocked = "appLocked"
	// DetailDenied: the user dismissed or failed the check.
	DetailDenied = "unlockDenied"
	// DetailInProgress: a check of the user is already shown.
	DetailInProgress = "unlockInProgress"
	// DetailUnavailable: nothing can check the user here.
	DetailUnavailable = "lockUnavailable"
	// DetailAvailable: the lock can only be turned off without a check when
	// nothing can check the user.
	DetailAvailable = "lockAvailable"
	// DetailNotEnabled: the lock is turned off.
	DetailNotEnabled = "lockNotEnabled"
	// ProblemIdleMinutes: the idle time is out of range (field idleMinutes).
	ProblemIdleMinutes = "lockIdleMinutes"
)

// Problems are the codes of the errors of Lock.
func Problems() []string {
	return []string{
		DetailLocked, DetailDenied, DetailInProgress, DetailUnavailable, DetailAvailable,
		DetailNotEnabled, ProblemIdleMinutes,
	}
}

// MaxIdleMinutes bounds Settings.IdleMinutes (12 hours).
const MaxIdleMinutes = 720

// Settings are what the user chose. IdleMinutes 0 turns the idle lock off.
type Settings struct {
	Enabled      bool `json:"enabled"`
	OnScreenLock bool `json:"onScreenLock"`
	IdleMinutes  int  `json:"idleMinutes"`
	OnMinimize   bool `json:"onMinimize"`
}

// DefaultSettings are the settings before the user changed any.
func DefaultSettings() Settings {
	return Settings{OnScreenLock: true, IdleMinutes: 15}
}

func (s Settings) Validate() error {
	if s.IdleMinutes < 0 || s.IdleMinutes > MaxIdleMinutes {
		return rpc.Problemf("idleMinutes", ProblemIdleMinutes,
			"idle minutes must be 0…%d, got %d", MaxIdleMinutes, s.IdleMinutes).
			WithParams(map[string]any{"max": MaxIdleMinutes})
	}
	return nil
}

func (s Settings) fires(t Trigger) bool {
	switch t {
	case TriggerManual:
		return true
	case TriggerScreenLock:
		return s.OnScreenLock
	case TriggerIdle:
		return s.IdleMinutes > 0
	case TriggerMinimized:
		return s.OnMinimize
	}
	return false
}

// State is the lock as the client shows it.
type State struct {
	Locked   bool     `json:"locked"`
	Settings Settings `json:"settings"`
}

// Change is one lock or unlock; Trigger is set when it locked.
type Change struct {
	Locked  bool    `json:"locked"`
	Trigger Trigger `json:"trigger,omitempty"`
}

type fileFormat struct {
	Version  int      `json:"version"`
	Settings Settings `json:"settings"`
}

const fileVersion = 1

// Lock is the lock state. Safe for concurrent use.
type Lock struct {
	path     string
	auth     Authenticator
	onChange func(Change)

	mu       sync.Mutex
	settings Settings
	locked   bool
	// checking is set while the user is asked: one dialog at a time.
	checking bool
	// generation grows on every lock, so a check that started before the
	// last lock (the screen locked while the dialog was up) unlocks nothing.
	generation uint64
	// cannotAsk is set when the last check found nothing to ask the user
	// with (polkit without an agent), which Available cannot tell beforehand.
	cannotAsk bool
}

// Open loads <dir>/applock.json (missing file = DefaultSettings). The lock
// starts locked when it is enabled: a restart of the backend must not
// unlock it. onChange runs on every change with the lock held, so it must not
// call back into Lock.
func Open(dir string, auth Authenticator, onChange func(Change)) (*Lock, error) {
	l := &Lock{
		path:     filepath.Join(dir, "applock.json"),
		auth:     auth,
		onChange: onChange,
		settings: DefaultSettings(),
	}
	data, err := os.ReadFile(l.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		var f fileFormat
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("%s: %w", l.path, err)
		}
		if f.Version > fileVersion {
			return nil, fmt.Errorf("%s: version %d of a newer Octobucket", l.path, f.Version)
		}
		if err := f.Settings.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", l.path, err)
		}
		l.settings = f.Settings
	}
	l.locked = l.settings.Enabled
	return l, nil
}

func (l *Lock) State() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return State{Locked: l.locked, Settings: l.settings}
}

func (l *Lock) Locked() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.locked
}

// Availability is whether the user can be checked here.
func (l *Lock) Availability(ctx context.Context) Availability { return l.auth.Available(ctx) }

// Lock locks the application at the user's request.
func (l *Lock) Lock() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.settings.Enabled {
		return rpc.Errorf(rpc.KindConflict, "the lock is turned off").WithDetail(DetailNotEnabled)
	}
	l.lockLocked(TriggerManual)
	return nil
}

// Trigger locks the application if the lock is enabled and the settings
// ask for t; it reports whether the application is locked now.
func (l *Lock) Trigger(t Trigger) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.settings.Enabled && l.settings.fires(t) {
		l.lockLocked(t)
	}
	return l.locked
}

func (l *Lock) lockLocked(t Trigger) {
	l.generation++
	if l.locked {
		return
	}
	l.locked = true
	l.changed(Change{Locked: true, Trigger: t})
}

func (l *Lock) changed(c Change) {
	if l.onChange != nil {
		l.onChange(c)
	}
}

// Unlock asks the user to authenticate and unlocks on success. It is a
// no-op when the application is not locked.
func (l *Lock) Unlock(ctx context.Context) error {
	l.mu.Lock()
	if !l.locked {
		l.mu.Unlock()
		return nil
	}
	gen, err := l.beginCheckLocked()
	l.mu.Unlock()
	if err != nil {
		return err
	}
	err = l.authenticate(ctx)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.checking = false
	if err != nil {
		return err
	}
	if l.locked && l.generation == gen {
		l.locked = false
		l.changed(Change{Locked: false})
	}
	return nil
}

// SetSettings saves new settings. Turning the lock on or off needs the user
// checked: turning it on so proves that unlocking works here, and it
// starts unlocked. Turning it off needs no check when nothing can check
// the user. While locked nothing can be changed.
func (l *Lock) SetSettings(ctx context.Context, s Settings) (State, error) {
	if err := s.Validate(); err != nil {
		return State{}, err
	}
	l.mu.Lock()
	if l.locked {
		l.mu.Unlock()
		return State{}, lockedError()
	}
	toggles := s.Enabled != l.settings.Enabled
	var gen uint64
	if toggles {
		var err error
		if gen, err = l.beginCheckLocked(); err != nil {
			l.mu.Unlock()
			return State{}, err
		}
	}
	l.mu.Unlock()

	if toggles {
		err := l.authenticate(ctx)
		if !s.Enabled && isUnavailable(err) {
			err = nil
		}
		l.mu.Lock()
		l.checking = false
		if err == nil && l.generation != gen {
			err = lockedError()
		}
		l.mu.Unlock()
		if err != nil {
			return State{}, err
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.locked {
		return State{}, lockedError()
	}
	if err := l.saveLocked(s); err != nil {
		return State{}, err
	}
	l.settings = s
	return State{Locked: l.locked, Settings: l.settings}, nil
}

// Disable turns the lock off while locked without checking the user. It is
// refused unless nothing can check the user here (the policy was removed
// after the lock was turned on, or the last check found no dialog to ask
// with): otherwise there would be no way back in.
func (l *Lock) Disable(ctx context.Context) error {
	a := l.auth.Available(ctx)
	// A canceled question looks like an unavailable service.
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.locked {
		return nil
	}
	if a.Status == StatusAvailable && !l.cannotAsk {
		return rpc.Errorf(rpc.KindConflict,
			"the user can be authenticated: unlock instead").WithDetail(DetailAvailable)
	}
	if l.checking {
		return inProgressError()
	}
	s := l.settings
	s.Enabled = false
	if err := l.saveLocked(s); err != nil {
		return err
	}
	l.settings = s
	l.locked = false
	l.changed(Change{Locked: false})
	return nil
}

// LockedError is the error of a method refused while the application is
// locked.
func LockedError() *rpc.Error { return lockedError() }

func lockedError() *rpc.Error {
	return rpc.Errorf(rpc.KindAppLocked, "the application is locked").WithDetail(DetailLocked)
}

func inProgressError() *rpc.Error {
	return rpc.Errorf(rpc.KindConflict, "the user is already being asked").WithDetail(DetailInProgress)
}

func (l *Lock) beginCheckLocked() (uint64, error) {
	if l.checking {
		return 0, inProgressError()
	}
	l.checking = true
	return l.generation, nil
}

// authenticate asks the user and turns the outcome into the error a
// client shows.
func (l *Lock) authenticate(ctx context.Context) error {
	if a := l.auth.Available(ctx); a.Status != StatusAvailable {
		if err := ctx.Err(); err != nil {
			return err
		}
		return unavailableError(a.Reason)
	}
	err := l.auth.Authenticate(ctx)
	l.mu.Lock()
	l.cannotAsk = errors.Is(err, ErrUnavailable)
	l.mu.Unlock()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrDenied):
		return rpc.Errorf(rpc.KindAccessDenied, "the user was not authenticated").WithDetail(DetailDenied)
	case errors.Is(err, ErrUnavailable):
		return unavailableError("")
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return fmt.Errorf("authenticate: %w", err)
}

func unavailableError(reason string) *rpc.Error {
	e := rpc.Errorf(rpc.KindNotImplemented, "the user cannot be authenticated here").
		WithDetail(DetailUnavailable)
	if reason != "" {
		e = e.WithParams(map[string]any{"reason": reason})
	}
	return e
}

func isUnavailable(err error) bool {
	var e *rpc.Error
	return errors.As(err, &e) && e.Data != nil && e.Data.Detail == DetailUnavailable
}

func (l *Lock) saveLocked(s Settings) error {
	data, err := json.MarshalIndent(fileFormat{Version: fileVersion, Settings: s}, "", "  ")
	if err != nil {
		return err
	}
	if err := config.WriteFileAtomic(l.path, data); err != nil {
		return fmt.Errorf("save %s: %w", l.path, err)
	}
	return nil
}
