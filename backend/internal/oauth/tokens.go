package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const (
	// defaultMargin is how long a token must still be valid to be used.
	defaultMargin  = time.Minute
	refreshTimeout = time.Minute
)

// Tokens keeps the tokens of connections fresh for a kind that signs in:
// it refreshes a token about to expire, one refresh per connection at a
// time, and writes the result with compare-and-swap (source.SecretWriter).
// The token is one secret of the connection in the shape of TokenSecret.
// Safe for concurrent use.
type Tokens struct {
	conns   source.Connections
	secrets source.SecretWriter
	client  *http.Client
	margin  time.Duration
	now     func() time.Time

	mu      sync.Mutex
	flights map[string]*flight
}

// flight is a refresh under way; the others of the connection wait for it.
type flight struct {
	done chan struct{}
	tok  source.Token
	err  error
}

// TokenOption configures Tokens.
type TokenOption interface {
	applyTokens(*Tokens)
}

type marginOption time.Duration

func (d marginOption) applyTokens(t *Tokens) { t.margin = time.Duration(d) }

// WithMargin sets how long a token must still be valid to be used as it is
// (default a minute).
func WithMargin(d time.Duration) TokenOption { return marginOption(d) }

type tokensClientOption struct{ c *http.Client }

func (o tokensClientOption) applyTokens(t *Tokens) { t.client = o.c }

// WithTokenClient sets the client of the refresh requests.
func WithTokenClient(c *http.Client) TokenOption { return tokensClientOption{c: c} }

// NewTokens reads the stored tokens through conns and writes refreshed
// ones through secrets; with secrets nil a refresh is kept in memory only.
func NewTokens(conns source.Connections, secrets source.SecretWriter, opts ...TokenOption) *Tokens {
	t := &Tokens{
		conns:   conns,
		secrets: secrets,
		client:  &http.Client{Timeout: 30 * time.Second},
		margin:  defaultMargin,
		now:     time.Now,
		flights: make(map[string]*flight),
	}
	for _, o := range opts {
		o.applyTokens(t)
	}
	return t
}

// Fresh returns the token of the target in its secret, refreshed with cfg
// when it is valid for less than the margin; force refreshes a token the
// service refused (a 401) unless another refresh has replaced it already.
// A draft (no ConnID) is refreshed in memory only. A refresh token the
// service no longer takes is an auth error with detail signInExpired.
func (t *Tokens) Fresh(ctx context.Context, tg source.Target, secret string, cfg source.SignIn, force bool) (source.Token, error) {
	had, err := tokenOf(tg, secret)
	if err != nil {
		return source.Token{}, err
	}
	if !force && t.valid(had) {
		return had, nil
	}
	if tg.ConnID == "" || t.secrets == nil {
		return t.refresh(ctx, cfg, had)
	}
	return t.shared(ctx, tg.ConnID, func(ctx context.Context) (source.Token, error) {
		return t.renew(ctx, tg, secret, cfg, had, force)
	})
}

// shared runs fn for the connection unless a run of it is under way, whose
// result it then waits for. The run is not bound to ctx: the callers that
// wait for it may outlast the one that started it.
func (t *Tokens) shared(
	ctx context.Context, connID string, fn func(ctx context.Context) (source.Token, error),
) (source.Token, error) {
	t.mu.Lock()
	if f, ok := t.flights[connID]; ok {
		t.mu.Unlock()
		select {
		case <-f.done:
			return f.tok, f.err
		case <-ctx.Done():
			return source.Token{}, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	t.flights[connID] = f
	t.mu.Unlock()

	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	f.tok, f.err = fn(runCtx)
	cancel()
	t.mu.Lock()
	delete(t.flights, connID)
	t.mu.Unlock()
	close(f.done)
	return f.tok, f.err
}

// renew refreshes the stored token of a saved connection, unless it is no
// longer the one the caller had and is valid (another refresh or a new
// sign-in was first), and stores the result if nothing replaced the stored
// token meanwhile; else the stored one wins.
func (t *Tokens) renew(
	ctx context.Context, tg source.Target, secret string, cfg source.SignIn, had source.Token, force bool,
) (source.Token, error) {
	cur, stored, err := t.stored(ctx, tg.ConnID, secret)
	if err != nil {
		return source.Token{}, err
	}
	replaced := cur.AccessToken.Reveal() != had.AccessToken.Reveal()
	if t.valid(cur) && (replaced || !force) {
		return cur, nil
	}
	next, err := t.refresh(ctx, cfg, cur)
	if err != nil {
		return source.Token{}, err
	}
	err = t.secrets.ReplaceSecrets(ctx, tg.ConnID,
		map[string]creds.Secret{secret: stored}, map[string]creds.Secret{secret: TokenSecret(next)})
	if errors.Is(err, source.ErrSecretsChanged) {
		cur, _, err = t.stored(ctx, tg.ConnID, secret)
		return cur, err
	}
	if err != nil {
		return source.Token{}, fmt.Errorf("store the refreshed token: %w", err)
	}
	return next, nil
}

func (t *Tokens) stored(ctx context.Context, connID, secret string) (source.Token, creds.Secret, error) {
	tg, err := t.conns.Target(ctx, connID)
	if err != nil {
		return source.Token{}, creds.Secret{}, err
	}
	tok, err := tokenOf(tg, secret)
	return tok, tg.Secrets[secret], err
}

// refresh asks the token endpoint for a new access token; a service that
// does not rotate refresh tokens leaves the old one in use.
func (t *Tokens) refresh(ctx context.Context, cfg source.SignIn, tok source.Token) (source.Token, error) {
	if tok.RefreshToken.IsEmpty() {
		return source.Token{}, expired("the token cannot be refreshed")
	}
	if err := checkEndpoint(cfg.TokenURL); err != nil {
		return source.Token{}, rpc.Errorf(rpc.KindInternal, "%v", err)
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, t.client)
	src := config(cfg, "").TokenSource(ctx, &oauth2.Token{
		RefreshToken: tok.RefreshToken.Reveal(),
		Expiry:       time.Unix(1, 0),
	})
	nt, err := src.Token()
	var re *oauth2.RetrieveError
	switch {
	case errors.As(err, &re) && re.ErrorCode == "invalid_grant":
		return source.Token{}, expired("the service refused the refresh token")
	case errors.As(err, &re):
		return source.Token{}, rpc.Errorf(rpc.KindAuth, "refresh the token: %v", err)
	case err != nil:
		return source.Token{}, rpc.Errorf(rpc.KindNetwork, "refresh the token: %v", err)
	}
	next := fromOAuth2(nt)
	if next.RefreshToken.IsEmpty() {
		next.RefreshToken = tok.RefreshToken
	}
	return next, nil
}

func (t *Tokens) valid(tok source.Token) bool {
	return tok.Expiry.IsZero() || tok.Expiry.Sub(t.now()) > t.margin
}

func tokenOf(tg source.Target, secret string) (source.Token, error) {
	s, ok := tg.Secrets[secret]
	if !ok || s.IsEmpty() {
		return source.Token{}, expired("the connection has no token")
	}
	tok, err := ParseToken(s)
	if err != nil {
		return source.Token{}, expired(err.Error())
	}
	return tok, nil
}

func expired(why string) *rpc.Error {
	return coded(rpc.KindAuth, source.ProblemSignInExpired, "%s: sign in again", why)
}
