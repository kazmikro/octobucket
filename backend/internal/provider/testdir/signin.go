package testdir

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/oauth"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// SignInID is the provider whose connections sign in to a fake
// authorization server: the route of a kind like Dropbox, without the
// service.
const SignInID = "testsignin"

// FieldAccount is the sign-in field of testsignin: its value is the account
// signed in as.
const FieldAccount = "account"

var _ source.SignInRuntime = Runtime{}

// NewSignIn returns the provider with the browser, transfers and sync of
// testpaths, whose token comes from signing in.
func NewSignIn() source.Provider {
	return provider{id: SignInID, paths: true, signIn: true, info: source.Info{
		Name: source.Text{Key: "provider.testsignin.name", Text: "Test folder with a sign-in"},
		Hint: source.Text{Key: "provider.testsignin.hint",
			Text: "A local folder reached by signing in to a fake service (debug only)"},
		Badge: "TS",
	}}
}

func accountField() source.Field {
	return source.Field{ID: FieldAccount, Type: source.FieldSignIn,
		Label:  source.Text{Key: "field.testsignin.account", Text: "Account"},
		Action: &source.Text{Key: "field.testsignin.account.action", Text: "Sign In…"}}
}

func (r Runtime) SignIn(p source.Provider, _ json.RawMessage) (source.SignIn, error) {
	if !variant(p).signIn || r.fake == nil {
		return source.SignIn{}, rpc.InvalidParamsf("provider %s has no sign-in", p.ID())
	}
	base, err := r.fake.url()
	if err != nil {
		return source.SignIn{}, rpc.Errorf(rpc.KindInternal, "start the fake authorization server: %v", err)
	}
	return source.SignIn{
		AuthURL:  base + "/authorize",
		TokenURL: base + "/token",
		ClientID: fakeClientID,
		Scopes:   []string{"files"},
		Params:   map[string]string{"token_access_type": "offline"},
		Modes:    []source.SignInMode{source.SignInBrowser, source.SignInCode},
	}, nil
}

// SignedIn asks the fake who the token belongs to.
func (r Runtime) SignedIn(ctx context.Context, p source.Provider, settings json.RawMessage, tok source.Token) (source.Grant, error) {
	if !variant(p).signIn || r.fake == nil {
		return source.Grant{}, rpc.InvalidParamsf("provider %s has no sign-in", p.ID())
	}
	who, err := r.whoAmI(ctx, tok.AccessToken)
	if err != nil {
		return source.Grant{}, fmt.Errorf("ask who signed in: %w", err)
	}
	return source.Grant{
		Secrets:  map[string]creds.Secret{SecretToken: oauth.TokenSecret(tok)},
		Settings: map[string]any{FieldAccount: who.Name, "accountId": who.ID},
		Account:  who.Name,
	}, nil
}

// whoAmI is the request a kind makes with the token of a connection: a
// 401 is an expired or revoked token.
func (r Runtime) whoAmI(ctx context.Context, access creds.Secret) (accountInfo, error) {
	base, err := r.fake.url()
	if err != nil {
		return accountInfo{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/userinfo", nil)
	if err != nil {
		return accountInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+access.Reveal())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return accountInfo{}, rpc.Errorf(rpc.KindNetwork, "the fake service: %v", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return accountInfo{}, errTokenRejected
	case resp.StatusCode != http.StatusOK:
		return accountInfo{}, rpc.Errorf(rpc.KindNetwork, "the fake service answered %s", resp.Status)
	}
	var who accountInfo
	if err := json.NewDecoder(resp.Body).Decode(&who); err != nil {
		return accountInfo{}, fmt.Errorf("the fake service: %w", err)
	}
	return who, nil
}

var errTokenRejected = errors.New("the service did not take the access token")

// signedIn checks the token of a target as every request of a real kind
// would: it has one, and the service takes it.
func (r Runtime) signedIn(ctx context.Context, t source.Target) error {
	_, err := r.access(ctx, t)
	return err
}

// access is a token of the target the service takes: refreshed before it
// expires, and once more when the service refuses it.
func (r Runtime) access(ctx context.Context, t source.Target) (source.Token, error) {
	tok, err := r.fresh(ctx, t, false)
	if err != nil {
		return source.Token{}, err
	}
	_, err = r.whoAmI(ctx, tok.AccessToken)
	if errors.Is(err, errTokenRejected) && r.tokens != nil {
		if tok, err = r.fresh(ctx, t, true); err != nil {
			return source.Token{}, err
		}
		_, err = r.whoAmI(ctx, tok.AccessToken)
	}
	if errors.Is(err, errTokenRejected) {
		return source.Token{}, rpc.Errorf(rpc.KindAuth, "connection %q: %v", t.Name, err)
	}
	return tok, err
}

func (r Runtime) fresh(ctx context.Context, t source.Target, force bool) (source.Token, error) {
	if r.fake == nil {
		return source.Token{}, errors.New("no fake authorization server")
	}
	if r.tokens == nil {
		return r.stored(t)
	}
	cfg, err := r.SignIn(t.Provider, t.Settings)
	if err != nil {
		return source.Token{}, err
	}
	return r.tokens.Fresh(ctx, t, SecretToken, cfg, force)
}

func (r Runtime) stored(t source.Target) (source.Token, error) {
	secret, ok := t.Secrets[SecretToken]
	if !ok {
		return source.Token{}, rpc.Errorf(rpc.KindAuth, "connection %q has no token: sign in again", t.Name)
	}
	tok, err := oauth.ParseToken(secret)
	if err != nil {
		return source.Token{}, rpc.Errorf(rpc.KindAuth, "connection %q: %v", t.Name, err)
	}
	return tok, nil
}

var _ source.MethodsRuntime = Runtime{}

// Methods are the knobs of the fake authorization server: revoke every
// token it issued, and count the refreshes it answered.
func (r Runtime) Methods() []source.Method {
	if r.fake == nil {
		return nil
	}
	return []source.Method{
		{Name: "debug.revokeSignIns", Handler: func(context.Context, json.RawMessage) (any, error) {
			r.fake.revoke()
			return rpc.Empty{}, nil
		}},
		{Name: "debug.signInRefreshes", Handler: func(context.Context, json.RawMessage) (any, error) {
			return map[string]int{"count": r.fake.refreshCount()}, nil
		}},
	}
}

func (Runtime) Refuse(connName string) error {
	return rpc.Errorf(rpc.KindNotImplemented, "connection %q is not a test folder", connName)
}
