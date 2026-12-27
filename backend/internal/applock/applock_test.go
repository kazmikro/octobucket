package applock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"octobucket/backend/internal/rpc"
)

// fakeAuth answers every check with err; block, when set, holds a check
// until it is closed.
type fakeAuth struct {
	mu      sync.Mutex
	avail   Availability
	err     error
	block   chan struct{}
	started chan struct{}
	checks  int
}

func newFakeAuth() *fakeAuth { return &fakeAuth{avail: Available()} }

func (f *fakeAuth) Available(context.Context) Availability {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.avail
}

func (f *fakeAuth) Authenticate(ctx context.Context) error {
	f.mu.Lock()
	f.checks++
	err, block, started := f.err, f.block, f.started
	f.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

type recorder struct {
	mu      sync.Mutex
	changes []Change
}

func (r *recorder) add(c Change) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changes = append(r.changes, c)
}

func (r *recorder) got() []Change {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.changes)
}

func open(t *testing.T, dir string, auth Authenticator) (*Lock, *recorder) {
	t.Helper()
	rec := &recorder{}
	l, err := Open(dir, auth, rec.add)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return l, rec
}

// enabled is a lock turned on with the default triggers.
func enabled(t *testing.T, auth *fakeAuth) (*Lock, *recorder, string) {
	t.Helper()
	dir := t.TempDir()
	l, rec := open(t, dir, auth)
	s := DefaultSettings()
	s.Enabled = true
	if _, err := l.SetSettings(t.Context(), s); err != nil {
		t.Fatalf("SetSettings(enabled): %v", err)
	}
	return l, rec, dir
}

func detailOf(err error) string {
	var e *rpc.Error
	if errors.As(err, &e) && e.Data != nil {
		return e.Data.Detail
	}
	return ""
}

func TestOpenWithoutFileIsUnlockedWithDefaults(t *testing.T) {
	l, _ := open(t, t.TempDir(), newFakeAuth())
	if got := l.State(); got.Locked || got.Settings != DefaultSettings() {
		t.Errorf("State() = %+v, want unlocked with %+v", got, DefaultSettings())
	}
}

// A restart of the backend must not open an enabled lock.
func TestOpenEnabledStartsLocked(t *testing.T) {
	auth := newFakeAuth()
	_, _, dir := enabled(t, auth)
	again, _ := open(t, dir, auth)
	if !again.Locked() {
		t.Fatal("reopened enabled lock is unlocked, want locked")
	}
}

func TestOpenRejectsBadFiles(t *testing.T) {
	tests := []struct {
		name string
		give string
	}{
		{"broken", "{"},
		{"newer", `{"version": 2, "settings": {}}`},
		{"invalid", `{"version": 1, "settings": {"idleMinutes": -1}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "applock.json"), []byte(tt.give), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(dir, newFakeAuth(), nil); err == nil {
				t.Errorf("Open(%s) = nil error, want one", tt.give)
			}
		})
	}
}

func TestTurningOnNeedsTheUser(t *testing.T) {
	auth := newFakeAuth()
	auth.err = ErrDenied
	l, _ := open(t, t.TempDir(), auth)
	s := DefaultSettings()
	s.Enabled = true
	_, err := l.SetSettings(t.Context(), s)
	if detailOf(err) != DetailDenied {
		t.Fatalf("SetSettings(enabled) with a denied check = %v, want %s", err, DetailDenied)
	}
	if l.State().Settings.Enabled {
		t.Error("a denied check turned the lock on")
	}
}

func TestTurningOnRefusedWhenUnavailable(t *testing.T) {
	auth := newFakeAuth()
	auth.avail = Unavailable(ReasonNotInstalled)
	l, _ := open(t, t.TempDir(), auth)
	s := DefaultSettings()
	s.Enabled = true
	if _, err := l.SetSettings(t.Context(), s); detailOf(err) != DetailUnavailable {
		t.Fatalf("SetSettings(enabled) unavailable = %v, want %s", err, DetailUnavailable)
	}
	if auth.checks != 0 {
		t.Errorf("checks = %d, want none when unavailable", auth.checks)
	}
}

func TestTurningOffWithoutAServiceNeedsNoCheck(t *testing.T) {
	auth := newFakeAuth()
	l, _, _ := enabled(t, auth)
	auth.avail = Unavailable(ReasonServiceUnavailable)
	s := l.State().Settings
	s.Enabled = false
	if _, err := l.SetSettings(t.Context(), s); err != nil {
		t.Fatalf("SetSettings(disabled) unavailable: %v", err)
	}
	if l.State().Settings.Enabled {
		t.Error("lock is still on")
	}
}

func TestChangingTriggersNeedsNoCheck(t *testing.T) {
	auth := newFakeAuth()
	l, _, dir := enabled(t, auth)
	before := auth.checks
	s := l.State().Settings
	s.IdleMinutes, s.OnMinimize = 0, true
	if _, err := l.SetSettings(t.Context(), s); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	if auth.checks != before {
		t.Errorf("checks = %d, want %d", auth.checks, before)
	}
	again, _ := open(t, dir, auth)
	if got := again.State().Settings; got != s {
		t.Errorf("reopened settings = %+v, want %+v", got, s)
	}
}

func TestSettingsValidated(t *testing.T) {
	l, _ := open(t, t.TempDir(), newFakeAuth())
	for _, minutes := range []int{-1, MaxIdleMinutes + 1} {
		s := DefaultSettings()
		s.IdleMinutes = minutes
		if _, err := l.SetSettings(t.Context(), s); detailOf(err) != ProblemIdleMinutes {
			t.Errorf("SetSettings(idle %d) = %v, want %s", minutes, err, ProblemIdleMinutes)
		}
	}
}

func TestTriggersFollowTheSettings(t *testing.T) {
	tests := []struct {
		name       string
		giveChange func(*Settings)
		giveTrig   Trigger
		wantLocked bool
	}{
		{"screen on", func(*Settings) {}, TriggerScreenLock, true},
		{"screen off", func(s *Settings) { s.OnScreenLock = false }, TriggerScreenLock, false},
		{"idle on", func(*Settings) {}, TriggerIdle, true},
		{"idle off", func(s *Settings) { s.IdleMinutes = 0 }, TriggerIdle, false},
		{"minimized off", func(*Settings) {}, TriggerMinimized, false},
		{"minimized on", func(s *Settings) { s.OnMinimize = true }, TriggerMinimized, true},
		{"unknown", func(*Settings) {}, Trigger("bogus"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, rec, _ := enabled(t, newFakeAuth())
			s := l.State().Settings
			tt.giveChange(&s)
			if _, err := l.SetSettings(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			if got := l.Trigger(tt.giveTrig); got != tt.wantLocked {
				t.Errorf("Trigger(%s) = %v, want %v", tt.giveTrig, got, tt.wantLocked)
			}
			var want []Change
			if tt.wantLocked {
				want = []Change{{Locked: true, Trigger: tt.giveTrig}}
			}
			if got := rec.got(); !slices.Equal(got, want) {
				t.Errorf("changes = %+v, want %+v", got, want)
			}
		})
	}
}

func TestTurnedOffLockDoesNotLock(t *testing.T) {
	l, rec := open(t, t.TempDir(), newFakeAuth())
	if l.Trigger(TriggerScreenLock) {
		t.Error("Trigger locked a turned-off lock")
	}
	if err := l.Lock(); detailOf(err) != DetailNotEnabled {
		t.Errorf("Lock() = %v, want %s", err, DetailNotEnabled)
	}
	if len(rec.got()) != 0 {
		t.Errorf("changes = %+v, want none", rec.got())
	}
}

func TestUnlock(t *testing.T) {
	auth := newFakeAuth()
	l, rec, _ := enabled(t, auth)
	if err := l.Lock(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.SetSettings(t.Context(), l.State().Settings); detailOf(err) != DetailLocked {
		t.Errorf("SetSettings while locked = %v, want %s", err, DetailLocked)
	}

	auth.err = ErrDenied
	if err := l.Unlock(t.Context()); detailOf(err) != DetailDenied {
		t.Fatalf("Unlock denied = %v, want %s", err, DetailDenied)
	}
	if !l.Locked() {
		t.Fatal("a denied check unlocked")
	}

	auth.err = nil
	if err := l.Unlock(t.Context()); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if l.Locked() {
		t.Fatal("still locked after a passed check")
	}
	want := []Change{{Locked: true, Trigger: TriggerManual}, {Locked: false}}
	if got := rec.got(); !slices.Equal(got, want) {
		t.Errorf("changes = %+v, want %+v", got, want)
	}
}

// One dialog at a time; a lock while the dialog is up wins over its result.
func TestUnlockWhileAskingAndLockedAgain(t *testing.T) {
	auth := newFakeAuth()
	l, _, _ := enabled(t, auth)
	if err := l.Lock(); err != nil {
		t.Fatal(err)
	}
	auth.block, auth.started = make(chan struct{}), make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() { done <- l.Unlock(context.Background()) }()
	<-auth.started

	if err := l.Unlock(t.Context()); detailOf(err) != DetailInProgress {
		t.Errorf("second Unlock = %v, want %s", err, DetailInProgress)
	}
	l.Trigger(TriggerScreenLock)
	close(auth.block)
	if err := <-done; err != nil {
		t.Fatalf("first Unlock: %v", err)
	}
	if !l.Locked() {
		t.Error("a check begun before the screen locked unlocked the application")
	}
}

func TestUnlockCanceled(t *testing.T) {
	auth := newFakeAuth()
	l, _, _ := enabled(t, auth)
	if err := l.Lock(); err != nil {
		t.Fatal(err)
	}
	auth.block = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.Unlock(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Unlock = %v, want context.Canceled", err)
	}
	auth.block = nil
	if err := l.Unlock(t.Context()); err != nil {
		t.Fatalf("Unlock after a canceled one: %v", err)
	}
}

func TestDisable(t *testing.T) {
	tests := []struct {
		name       string
		giveAvail  Availability
		giveErr    error // of an Unlock tried before
		wantDetail string
	}{
		{"available", Available(), ErrDenied, DetailAvailable},
		{"service gone", Unavailable(ReasonNotInstalled), nil, ""},
		{"no dialog", Available(), ErrUnavailable, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auth := newFakeAuth()
			l, _, dir := enabled(t, auth)
			if err := l.Lock(); err != nil {
				t.Fatal(err)
			}
			auth.avail = tt.giveAvail
			if tt.giveErr != nil {
				auth.err = tt.giveErr
				if err := l.Unlock(t.Context()); err == nil {
					t.Fatal("Unlock passed, want an error")
				}
			}
			err := l.Disable(t.Context())
			if detailOf(err) != tt.wantDetail || (tt.wantDetail == "" && err != nil) {
				t.Fatalf("Disable() = %v, want detail %q", err, tt.wantDetail)
			}
			if tt.wantDetail != "" {
				return
			}
			if l.Locked() {
				t.Error("still locked after Disable")
			}
			if again, _ := open(t, dir, auth); again.State().Settings.Enabled {
				t.Error("Disable did not save the lock turned off")
			}
		})
	}
}

// A canceled request must not pass for a missing service: Disable would
// turn the lock off without a check.
func TestDisableCanceledDoesNothing(t *testing.T) {
	auth := newFakeAuth()
	l, _, _ := enabled(t, auth)
	if err := l.Lock(); err != nil {
		t.Fatal(err)
	}
	auth.avail = Unavailable(ReasonServiceUnavailable)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.Disable(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Disable(canceled) = %v, want context.Canceled", err)
	}
	if !l.Locked() || !l.State().Settings.Enabled {
		t.Error("a canceled Disable turned the lock off")
	}
}
