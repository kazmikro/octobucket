package polkit

import (
	"context"
	"errors"
	"testing"

	"octobucket/backend/internal/applock"
)

type fakeAuthority struct {
	ids       []string
	idsErr    error
	res       authorization
	checkErr  error
	canceled  []string
	wait      bool
	closed    bool
	gotCancel string
}

func (f *fakeAuthority) actions(context.Context) ([]string, error) { return f.ids, f.idsErr }

func (f *fakeAuthority) check(ctx context.Context, cancelID string) (authorization, error) {
	f.gotCancel = cancelID
	if f.wait {
		<-ctx.Done()
		return authorization{}, ctx.Err()
	}
	return f.res, f.checkErr
}

func (f *fakeAuthority) cancel(id string) { f.canceled = append(f.canceled, id) }

func (f *fakeAuthority) close() { f.closed = true }

func with(f *fakeAuthority, err error) *Authenticator {
	return &Authenticator{connect: func() (authority, error) {
		if err != nil {
			return nil, err
		}
		return f, nil
	}}
}

func TestAvailable(t *testing.T) {
	tests := []struct {
		name       string
		giveIDs    []string
		giveErr    error
		giveDial   error
		wantStatus applock.Status
		wantReason string
	}{
		{"installed", []string{"x", ActionID}, nil, nil, applock.StatusAvailable, ""},
		{"not installed", []string{"x"}, nil, nil, applock.StatusUnavailable, applock.ReasonNotInstalled},
		{"no polkit", nil, errors.New("no service"), nil, applock.StatusUnavailable, applock.ReasonServiceUnavailable},
		{"no bus", nil, nil, errors.New("no bus"), applock.StatusUnavailable, applock.ReasonServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := with(&fakeAuthority{ids: tt.giveIDs, idsErr: tt.giveErr}, tt.giveDial).Available(t.Context())
			if got.Status != tt.wantStatus || got.Reason != tt.wantReason {
				t.Errorf("Available() = %+v, want %s/%s", got, tt.wantStatus, tt.wantReason)
			}
		})
	}
}

func TestAuthenticate(t *testing.T) {
	tests := []struct {
		name    string
		give    authorization
		giveErr error
		want    error
	}{
		{"authorized", authorization{Authorized: true}, nil, nil},
		{"dismissed", authorization{Details: map[string]string{"polkit.dismissed": "true"}}, nil, applock.ErrDenied},
		{"wrong password", authorization{}, nil, applock.ErrDenied},
		{"no agent", authorization{Challenge: true}, nil, applock.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAuthority{res: tt.give, checkErr: tt.giveErr}
			err := with(f, nil).Authenticate(t.Context())
			if !errors.Is(err, tt.want) || (tt.want == nil && err != nil) {
				t.Errorf("Authenticate() = %v, want %v", err, tt.want)
			}
			if !f.closed {
				t.Error("connection left open")
			}
		})
	}
}

func TestAuthenticateFailedCall(t *testing.T) {
	f := &fakeAuthority{checkErr: errors.New("boom")}
	err := with(f, nil).Authenticate(t.Context())
	if err == nil || errors.Is(err, applock.ErrDenied) || errors.Is(err, applock.ErrUnavailable) {
		t.Errorf("Authenticate() = %v, want a plain error", err)
	}
}

// A canceled request closes the dialog the agent still shows.
func TestAuthenticateCanceledClosesTheDialog(t *testing.T) {
	f := &fakeAuthority{wait: true}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := with(f, nil).Authenticate(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Authenticate() = %v, want context.Canceled", err)
	}
	if len(f.canceled) != 1 || f.canceled[0] != f.gotCancel || f.gotCancel == "" {
		t.Errorf("canceled %v, want the check's id %q", f.canceled, f.gotCancel)
	}
}
