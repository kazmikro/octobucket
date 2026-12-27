// Package polkit checks the user with polkit: the desktop's polkit agent
// (polkit-kde-agent on KDE) asks for the user's password, or a fingerprint
// where PAM is set up for it. The action comes from the policy file the
// package installs; without it (or in a sandbox without the system bus)
// polkit is unavailable.
package polkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"

	"octobucket/backend/internal/applock"
)

// ActionID is the action of the installed policy
// (frontend/data/org.octobucket.Octobucket.unlock.policy).
const ActionID = "org.octobucket.Octobucket.unlock"

const (
	busName       = "org.freedesktop.PolicyKit1"
	authorityPath = "/org/freedesktop/PolicyKit1/Authority"
	authorityIfc  = "org.freedesktop.PolicyKit1.Authority"

	// allowUserInteraction lets polkit show the agent's dialog.
	allowUserInteraction uint32 = 1
)

// availableTimeout bounds the question whether polkit is there: a missing
// service must not hold the settings page.
const availableTimeout = 5 * time.Second

// authority is what Authenticator needs of polkit, so its answers can be
// tested without a system bus.
type authority interface {
	actions(ctx context.Context) ([]string, error)
	// check asks polkit about the calling process; it blocks while the
	// dialog is up.
	check(ctx context.Context, cancelID string) (authorization, error)
	cancel(cancelID string)
	close()
}

// authorization is polkit's AuthorizationResult.
type authorization struct {
	Authorized bool
	Challenge  bool
	Details    map[string]string
}

// Authenticator is the applock.Authenticator of polkit. Each call opens its
// own system bus connection: the backend rarely asks, and a connection kept
// open would outlive a restarted polkit.
type Authenticator struct {
	connect func() (authority, error)
}

var _ applock.Authenticator = (*Authenticator)(nil)

func New() *Authenticator { return &Authenticator{connect: connectSystemBus} }

func (a *Authenticator) Available(ctx context.Context) applock.Availability {
	ctx, cancel := context.WithTimeout(ctx, availableTimeout)
	defer cancel()
	auth, err := a.connect()
	if err != nil {
		return applock.Unavailable(applock.ReasonServiceUnavailable)
	}
	defer auth.close()
	ids, err := auth.actions(ctx)
	if err != nil {
		return applock.Unavailable(applock.ReasonServiceUnavailable)
	}
	if !slices.Contains(ids, ActionID) {
		return applock.Unavailable(applock.ReasonNotInstalled)
	}
	return applock.Available()
}

func (a *Authenticator) Authenticate(ctx context.Context) error {
	auth, err := a.connect()
	if err != nil {
		return fmt.Errorf("%w: %v", applock.ErrUnavailable, err)
	}
	defer auth.close()
	cancelID, err := newCancelID()
	if err != nil {
		return err
	}
	res, err := auth.check(ctx, cancelID)
	if ctx.Err() != nil {
		// Closes the dialog the agent still shows.
		auth.cancel(cancelID)
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("polkit CheckAuthorization: %w", err)
	}
	switch {
	case res.Authorized:
		return nil
	case res.Details["polkit.dismissed"] == "true":
		return applock.ErrDenied
	case res.Challenge:
		// polkit could have asked but did not: no agent runs in the session.
		return applock.ErrUnavailable
	}
	return applock.ErrDenied
}

func newCancelID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "octobucket-" + hex.EncodeToString(b), nil
}

type busAuthority struct {
	conn *dbus.Conn
	obj  dbus.BusObject
}

func connectSystemBus() (authority, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	return &busAuthority{conn: conn, obj: conn.Object(busName, authorityPath)}, nil
}

func (b *busAuthority) actions(ctx context.Context) ([]string, error) {
	var descs []struct {
		ActionID         string
		Description      string
		Message          string
		VendorName       string
		VendorURL        string
		IconName         string
		ImplicitAny      uint32
		ImplicitInactive uint32
		ImplicitActive   uint32
		Annotations      map[string]string
	}
	if err := b.obj.CallWithContext(ctx, authorityIfc+".EnumerateActions", 0, "").Store(&descs); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(descs))
	for _, d := range descs {
		ids = append(ids, d.ActionID)
	}
	return ids, nil
}

// subject is polkit's Subject of this connection: polkit finds the process
// behind the bus name, and its session decides allow_active.
type subject struct {
	Kind    string
	Details map[string]dbus.Variant
}

func (b *busAuthority) check(ctx context.Context, cancelID string) (authorization, error) {
	names := b.conn.Names()
	if len(names) == 0 {
		return authorization{}, errors.New("no unique name on the system bus")
	}
	subj := subject{
		Kind:    "system-bus-name",
		Details: map[string]dbus.Variant{"name": dbus.MakeVariant(names[0])},
	}
	var res authorization
	err := b.obj.CallWithContext(ctx, authorityIfc+".CheckAuthorization", 0,
		subj, ActionID, map[string]string{}, allowUserInteraction, cancelID).Store(&res)
	return res, err
}

func (b *busAuthority) cancel(cancelID string) {
	ctx, cancel := context.WithTimeout(context.Background(), availableTimeout)
	defer cancel()
	// Best effort: the dialog closes by itself once this connection is gone.
	_ = b.obj.CallWithContext(ctx, authorityIfc+".CancelCheckAuthorization", 0, cancelID).Err
}

func (b *busAuthority) close() { _ = b.conn.Close() }
