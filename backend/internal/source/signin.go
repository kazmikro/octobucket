package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"octobucket/backend/internal/creds"
)

// SignInRuntime is the runtime of a kind whose connections get their
// secrets by signing in to the service (OAuth 2.0 authorization code with
// PKCE). The core runs the sign-in; the kind says where and what it keeps.
type SignInRuntime interface {
	// SignIn is how a connection of the provider with these (normalized)
	// settings signs in.
	SignIn(p Provider, settings json.RawMessage) (SignIn, error)
	// SignedIn turns the tokens of a finished sign-in into what the
	// connection stores; it may ask the service who signed in.
	SignedIn(ctx context.Context, p Provider, settings json.RawMessage, tok Token) (Grant, error)
}

// SignInMode is how the authorization code comes back.
type SignInMode string

const (
	// SignInBrowser redirects the browser to a listener on 127.0.0.1.
	SignInBrowser SignInMode = "browser"
	// SignInCode has no redirect: the service shows a code the user pastes.
	SignInCode SignInMode = "code"
)

// SignIn is the authorization server of a provider and what to ask it for.
type SignIn struct {
	AuthURL  string
	TokenURL string
	ClientID string
	// ClientSecret is empty for a public client (PKCE only).
	ClientSecret creds.Secret
	Scopes       []string
	// Params are extra params of the authorization request.
	Params map[string]string
	// Modes are the modes the service allows, the preferred first.
	Modes []SignInMode
	// LoopbackPorts are the ports registered with the service for the
	// browser mode; none: any port.
	LoopbackPorts []int
}

// Token is what the authorization server issued.
type Token struct {
	AccessToken  creds.Secret
	RefreshToken creds.Secret
	// Expiry of the access token; zero: it does not expire.
	Expiry time.Time
}

// Grant is what a finished sign-in gives a draft: secrets by the kind's
// secret names, settings put at the top level of the draft's settings (the
// value of the sign-in field among them) and the account as clients show it.
type Grant struct {
	Secrets  map[string]creds.Secret
	Settings map[string]any
	Account  string
}

// Problems of signing in: no sign-in and no stored token (on the sign-in
// field), a sign-in the backend no longer has (restarted, expired, of
// another provider), the user refused, no answer in time, the service
// refused the code (params.message: its words), and a refresh token the
// service no longer takes.
const (
	ProblemSignInRequired = "signInRequired"
	ProblemSignInStale    = "signInStale"
	ProblemSignInDenied   = "signInDenied"
	ProblemSignInTimedOut = "signInTimedOut"
	ProblemSignInFailed   = "signInFailed"
	ProblemSignInExpired  = "signInExpired"
)

// WithTopSettings returns settings with the values of top put at its top
// level, replacing what was there.
func WithTopSettings(settings json.RawMessage, top map[string]any) (json.RawMessage, error) {
	if len(top) == 0 {
		return settings, nil
	}
	root := map[string]any{}
	if t := bytes.TrimSpace(settings); len(t) > 0 && !bytes.Equal(t, []byte("null")) {
		if err := json.Unmarshal(settings, &root); err != nil {
			return nil, fmt.Errorf("settings: %w", err)
		}
	}
	for k, v := range top {
		root[k] = v
	}
	return json.Marshal(root)
}
