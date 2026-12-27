package app

import (
	"encoding/json"
	"slices"
	"testing"

	"octobucket/backend/internal/applock"
	"octobucket/backend/internal/rpc"
)

func lockState(t *testing.T, raw string) applock.State {
	t.Helper()
	var s applock.State
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("lock state %s: %v", raw, err)
	}
	return s
}

func turnLockOn(b *wireBackend) {
	b.t.Helper()
	s := applock.DefaultSettings()
	s.Enabled = true
	b.call("lock.setSettings", map[string]any{"settings": s})
}

// A locked backend answers only unlocking and the few methods that show
// nothing of the user's data; unlocking serves everything again.
func TestLockedBackendRefusesMethods(t *testing.T) {
	b := startWireBackend(t)
	turnLockOn(b)
	b.call("lock.lock", nil)

	_, rerr := b.try("connection.list", nil)
	if rerr.Kind() != rpc.KindAppLocked || rerr.Data.Detail != applock.DetailLocked {
		t.Fatalf("connection.list while locked = %v, want %s/%s", rerr, rpc.KindAppLocked, applock.DetailLocked)
	}
	for _, m := range []string{"app.activity", "lock.state", "lock.profile"} {
		if _, rerr := b.try(m, nil); rerr != nil {
			t.Errorf("%s while locked: %v", m, rerr)
		}
	}

	b.call("debug.setUnlockResult", map[string]string{"result": "deny"})
	if _, rerr := b.try("lock.unlock", nil); rerr.Kind() != rpc.KindAccessDenied {
		t.Fatalf("lock.unlock denied = %v, want %s", rerr, rpc.KindAccessDenied)
	}
	b.call("debug.setUnlockResult", map[string]string{"result": "allow"})
	if s := lockState(t, b.call("lock.unlock", nil)); s.Locked {
		t.Fatal("lock.unlock answered still locked")
	}
	b.call("connection.list", nil)

	want := []string{`{"locked":true,"trigger":"manual"}`, `{"locked":false}`}
	if got := b.notified(LockChangedMethod); !slices.Equal(got, want) {
		t.Errorf("%s notifications = %v, want %v", LockChangedMethod, got, want)
	}
}

func TestEnabledLockLocksTheNextStart(t *testing.T) {
	dir := t.TempDir()
	first := startWireBackendIn(t, dir)
	turnLockOn(first)
	first.close()

	again := startWireBackendIn(t, dir)
	if s := lockState(t, again.call("lock.state", nil)); !s.Locked || !s.Settings.Enabled {
		t.Fatalf("lock.state after a restart = %+v, want locked", s)
	}
	if _, rerr := again.try("connection.list", nil); rerr.Kind() != rpc.KindAppLocked {
		t.Fatalf("connection.list after a restart = %v, want %s", rerr, rpc.KindAppLocked)
	}
}

func TestLockTrigger(t *testing.T) {
	b := startWireBackend(t)
	if _, rerr := b.try("lock.trigger", map[string]string{"trigger": "screenLock"}); rerr.Kind() != rpc.KindInvalidParams {
		t.Errorf("lock.trigger screenLock = %v, want %s", rerr, rpc.KindInvalidParams)
	}
	if s := lockState(t, b.call("lock.trigger", map[string]string{"trigger": "idle"})); s.Locked {
		t.Error("idle locked a turned-off lock")
	}
	turnLockOn(b)
	if s := lockState(t, b.call("lock.trigger", map[string]string{"trigger": "minimized"})); s.Locked {
		t.Error("minimized locked with onMinimize off")
	}
	if s := lockState(t, b.call("lock.trigger", map[string]string{"trigger": "idle"})); !s.Locked {
		t.Error("idle did not lock")
	}
}

func TestLockDisableOnlyWithoutAWayToUnlock(t *testing.T) {
	b := startWireBackend(t)
	turnLockOn(b)
	b.call("lock.lock", nil)
	if _, rerr := b.try("lock.disable", nil); rerr == nil || rerr.Data.Detail != applock.DetailAvailable {
		t.Fatalf("lock.disable with a way to unlock = %v, want %s", rerr, applock.DetailAvailable)
	}
	b.call("debug.setUnlockResult", map[string]string{"result": "unavailable"})
	var p lockProfile
	if err := json.Unmarshal([]byte(b.call("lock.profile", nil)), &p); err != nil {
		t.Fatal(err)
	}
	if p.Unlock.Status != applock.StatusUnavailable || p.Unlock.Reason != applock.ReasonNotInstalled {
		t.Errorf("lock.profile unlock = %+v, want unavailable/%s", p.Unlock, applock.ReasonNotInstalled)
	}
	if s := lockState(t, b.call("lock.disable", nil)); s.Locked || s.Settings.Enabled {
		t.Errorf("lock.disable = %+v, want unlocked and off", s)
	}
}
