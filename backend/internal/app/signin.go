package app

import (
	"context"
	"maps"
	"time"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/oauth"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

type signInStartParams struct {
	// ID of the saved connection being edited ("" for a new one): the
	// result says whether the account is another one.
	ID    string            `json:"id,omitempty"`
	Draft conn.Input        `json:"draft"`
	Mode  source.SignInMode `json:"mode,omitempty"`
}

type signInStarted struct {
	SignInID  string              `json:"signInId"`
	URL       string              `json:"url"`
	Modes     []source.SignInMode `json:"modes"`
	ExpiresAt time.Time           `json:"expiresAt"`
}

type signInParams struct {
	SignInID string `json:"signInId"`
}

func (p *signInParams) Validate() error { return required("signInId", p.SignInID) }

type signInCompleteParams struct {
	SignInID string `json:"signInId"`
	Code     string `json:"code"`
}

func (p *signInCompleteParams) Validate() error {
	if err := required("signInId", p.SignInID); err != nil {
		return err
	}
	return required("code", p.Code)
}

type signInResult struct {
	Account string `json:"account"`
	// AccountChanged: signed in to the edited connection as an account
	// that reaches other storage than the saved one.
	AccountChanged bool `json:"accountChanged"`
}

var (
	_ rpc.Validator = (*signInParams)(nil)
	_ rpc.Validator = (*signInCompleteParams)(nil)
)

func (a *App) registerSignIn() {
	s := a.srv
	s.Handle("signin.start", rpc.Typed(a.signInStart))
	s.Handle("signin.wait", rpc.Typed(a.signInWait))
	s.Handle("signin.complete", rpc.Typed(a.signInComplete))
	s.Handle("signin.cancel", rpc.Typed(a.signInCancel))
}

// signInStart normalizes the draft as provider.resolve does (its problems,
// such as a missing name, do not stop a sign-in) and starts signing in to
// the service of its provider.
func (a *App) signInStart(_ context.Context, p signInStartParams) (signInStarted, error) {
	in := p.Draft
	in.Secrets, in.Files, in.SignIn = maps.Clone(p.Draft.Secrets), nil, ""
	mode := source.SecretRequired
	if p.ID != "" {
		mode = source.SecretOptional
	}
	if err := a.conns.Resolve(&in, mode); err != nil {
		if _, problems := conn.FieldErrors(err); !problems {
			return signInStarted{}, err
		}
	}
	pr, ok := a.providers.Provider(in.Provider)
	if !ok {
		return signInStarted{}, rpc.Problemf("provider", conn.ProblemUnknownProvider, "unknown provider %q", in.Provider)
	}
	st, err := a.signIns.Start(oauth.Request{Provider: pr, Settings: in.Settings, Mode: p.Mode, ConnID: p.ID})
	if err != nil {
		return signInStarted{}, err
	}
	return signInStarted{SignInID: st.ID, URL: st.URL, Modes: st.Modes, ExpiresAt: st.ExpiresAt}, nil
}

func (a *App) signInWait(ctx context.Context, p signInParams) (signInResult, error) {
	res, err := a.signIns.Wait(ctx, p.SignInID)
	if err != nil {
		return signInResult{}, err
	}
	return a.signInResult(res), nil
}

func (a *App) signInComplete(ctx context.Context, p signInCompleteParams) (signInResult, error) {
	res, err := a.signIns.Complete(ctx, p.SignInID, p.Code)
	if err != nil {
		return signInResult{}, err
	}
	return a.signInResult(res), nil
}

func (a *App) signInCancel(_ context.Context, p signInParams) (rpc.Empty, error) {
	a.signIns.Cancel(p.SignInID)
	return rpc.Empty{}, nil
}

func (a *App) signInResult(res oauth.Result) signInResult {
	out := signInResult{Account: res.Account}
	if res.ConnID == "" {
		return out
	}
	saved, err := a.conns.Get(res.ConnID)
	if err != nil || saved.Provider != res.Provider.ID() {
		return out
	}
	signed := saved
	signed.Settings = res.Settings
	out.AccountChanged = a.conns.StorageKey(saved) != a.conns.StorageKey(signed)
	return out
}
