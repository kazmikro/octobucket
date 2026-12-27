package app

import (
	"context"
	"strings"
	"sync"

	"octobucket/backend/internal/applock"
	"octobucket/backend/internal/applock/screensaver"
	"octobucket/backend/internal/rpc"
)

// LockChangedMethod is the notification of every lock and unlock.
const LockChangedMethod = "lock.changed"

// servedWhileLocked are the methods outside lock.* a locked backend answers:
// the handshake, quitting (app.activity is what the quit guard asks, its job
// names hidden while locked), making way for an application and the test switch of the debug unlock.
var servedWhileLocked = map[string]bool{
	"hello": true, "ping": true, "shutdown": true, "app.activity": true,
	MakeWayMethod:           true,
	"debug.setUnlockResult": true,
}

// openLock opens the application lock and puts it in front of every method.
func (a *App) openLock(dir string, auth applock.Authenticator, debug bool) error {
	if debug {
		a.debugAuth = &debugAuthenticator{}
		auth = a.debugAuth
	}
	if auth == nil {
		auth = noAuthenticator{}
	}
	l, err := applock.Open(dir, auth, a.lockChanged)
	if err != nil {
		return err
	}
	a.appLock = l
	a.screenLock = applock.Available()
	// Tests must not lock when the developer's screen does.
	if !debug {
		w, err := screensaver.Watch(func() { l.Trigger(applock.TriggerScreenLock) })
		if err != nil {
			a.log.Info("cannot watch the screen lock", "err", err)
			a.screenLock = applock.Unavailable(applock.ReasonScreenWatchUnavailable)
		} else {
			a.screenWatch = w
		}
	}
	a.srv.SetGate(a.gate)
	return nil
}

func (a *App) closeLock() {
	if a.screenWatch == nil {
		return
	}
	if err := a.screenWatch.Close(); err != nil {
		a.log.Warn("cannot stop watching the screen lock", "err", err)
	}
	a.screenWatch = nil
}

func (a *App) gate(method string) error {
	if a.appLock == nil || !a.appLock.Locked() ||
		strings.HasPrefix(method, "lock.") || servedWhileLocked[method] {
		return nil
	}
	return applock.LockedError()
}

func (a *App) locked() bool { return a.appLock != nil && a.appLock.Locked() }

// lockChanged runs with the lock held (applock.Open): it only notifies and
// drops what the runtimes keep of the connections, which reconnect on the
// first call after unlocking. Transfers and jobs already running go on.
func (a *App) lockChanged(c applock.Change) {
	if c.Locked {
		for _, conn := range a.conns.List() {
			a.providers.Forget(conn.ID)
			a.forgetProfiles(conn.ID)
		}
	}
	_ = a.srv.Notify(LockChangedMethod, c)
}

type lockProfile struct {
	// Unlock is whether the user can be checked here, so the lock can be
	// turned on.
	Unlock     applock.Availability `json:"unlock"`
	ScreenLock applock.Availability `json:"screenLock"`
}

type lockTriggerParams struct {
	Trigger applock.Trigger `json:"trigger"`
}

func (p *lockTriggerParams) Validate() error {
	// The backend watches the screen lock itself; manual is lock.lock.
	if p.Trigger != applock.TriggerIdle && p.Trigger != applock.TriggerMinimized {
		return rpc.InvalidParamsf("trigger must be idle or minimized, got %q", p.Trigger)
	}
	return nil
}

type lockSettingsParams struct {
	Settings applock.Settings `json:"settings"`
}

func (a *App) registerLock(debug bool) {
	a.srv.Handle("lock.profile", rpc.Typed(func(ctx context.Context, _ rpc.Empty) (lockProfile, error) {
		unlock := a.appLock.Availability(ctx)
		if err := ctx.Err(); err != nil {
			return lockProfile{}, err
		}
		return lockProfile{Unlock: unlock, ScreenLock: a.screenLock}, nil
	}))
	a.srv.Handle("lock.state", rpc.Typed(func(context.Context, rpc.Empty) (applock.State, error) {
		return a.appLock.State(), nil
	}))
	a.srv.Handle("lock.lock", rpc.Typed(func(context.Context, rpc.Empty) (applock.State, error) {
		if err := a.appLock.Lock(); err != nil {
			return applock.State{}, err
		}
		return a.appLock.State(), nil
	}))
	a.srv.Handle("lock.trigger", rpc.Typed(func(_ context.Context, p lockTriggerParams) (applock.State, error) {
		a.appLock.Trigger(p.Trigger)
		return a.appLock.State(), nil
	}))
	a.srv.Handle("lock.unlock", rpc.Typed(func(ctx context.Context, _ rpc.Empty) (applock.State, error) {
		if err := a.appLock.Unlock(ctx); err != nil {
			return applock.State{}, err
		}
		return a.appLock.State(), nil
	}))
	a.srv.Handle("lock.setSettings", rpc.Typed(
		func(ctx context.Context, p lockSettingsParams) (applock.State, error) {
			return a.appLock.SetSettings(ctx, p.Settings)
		}))
	a.srv.Handle("lock.disable", rpc.Typed(func(ctx context.Context, _ rpc.Empty) (applock.State, error) {
		if err := a.appLock.Disable(ctx); err != nil {
			return applock.State{}, err
		}
		return a.appLock.State(), nil
	}))
	if debug {
		a.srv.Handle("debug.setUnlockResult", rpc.Typed(a.setUnlockResult))
	}
}

// noAuthenticator stands in where the platform has no way to check the
// user: the lock cannot be turned on.
type noAuthenticator struct{}

func (noAuthenticator) Available(context.Context) applock.Availability {
	return applock.Unavailable(applock.ReasonServiceUnavailable)
}

func (noAuthenticator) Authenticate(context.Context) error { return applock.ErrUnavailable }

// debugAuthenticator answers checks as debug.setUnlockResult told it
// (allow before that), without a dialog.
type debugAuthenticator struct {
	mu     sync.Mutex
	result string
}

const (
	unlockAllow       = "allow"
	unlockDeny        = "deny"
	unlockUnavailable = "unavailable"
	// unlockNoDialog: available, but nothing shows the dialog.
	unlockNoDialog = "noDialog"
)

func (d *debugAuthenticator) get() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.result
}

func (d *debugAuthenticator) Available(context.Context) applock.Availability {
	if d.get() == unlockUnavailable {
		return applock.Unavailable(applock.ReasonNotInstalled)
	}
	return applock.Available()
}

func (d *debugAuthenticator) Authenticate(context.Context) error {
	switch d.get() {
	case unlockDeny:
		return applock.ErrDenied
	case unlockUnavailable, unlockNoDialog:
		return applock.ErrUnavailable
	}
	return nil
}

type unlockResultParams struct {
	Result string `json:"result"`
}

func (p *unlockResultParams) Validate() error {
	switch p.Result {
	case unlockAllow, unlockDeny, unlockUnavailable, unlockNoDialog:
		return nil
	}
	return rpc.InvalidParamsf("result must be allow, deny, unavailable or noDialog, got %q", p.Result)
}

func (a *App) setUnlockResult(_ context.Context, p unlockResultParams) (rpc.Empty, error) {
	a.debugAuth.mu.Lock()
	defer a.debugAuth.mu.Unlock()
	a.debugAuth.result = p.Result
	return rpc.Empty{}, nil
}
