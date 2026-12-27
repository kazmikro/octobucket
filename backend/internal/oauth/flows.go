// Package oauth signs connections in to their services (OAuth 2.0
// authorization code with PKCE: RFC 6749, 7636 and 8252) and keeps their
// tokens fresh. It knows no kind: where to sign in and what a finished
// sign-in gives comes from the kind's source.SignInRuntime.
//
// golang.org/x/oauth2 is a library of the core here, as long as no kind
// claims it as its own (kindFamilies in provider/builtin/imports_test.go).
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const (
	// waitLimit is how long a sign-in waits for the browser or a code.
	waitLimit = 10 * time.Minute
	// grantLife is how long a finished sign-in waits for a draft to use it.
	grantLife = 30 * time.Minute
	// maxPending sign-ins wait at once; a new one cancels the oldest.
	maxPending      = 4
	exchangeTimeout = time.Minute
)

// Redactor learns the secrets a sign-in handles (creds.Redactor).
type Redactor interface {
	Add(value creds.Secret)
}

// Flows runs the sign-ins of drafts and keeps their grants until a draft
// is saved with one (Consume) or they expire. Safe for concurrent use.
type Flows struct {
	reg      *source.Registry
	redactor Redactor
	client   *http.Client
	now      func() time.Time

	// Limits, shorter in tests.
	waitLimit time.Duration
	grantLife time.Duration

	mu     sync.Mutex
	flows  map[string]*flow
	seq    int
	closed bool
	wg     sync.WaitGroup // the listeners
}

type flow struct {
	seq      int
	id       string
	provider source.Provider
	rt       source.SignInRuntime
	connID   string
	settings json.RawMessage
	conf     *oauth2.Config
	verifier string
	state    string
	// path is the redirect path of the browser mode; srv answers it on ln.
	path string
	ln   net.Listener
	srv  *http.Server

	timer   *time.Timer
	cancel  context.CancelFunc // of the exchange under way
	claimed bool               // a code was taken: no other is
	done    chan struct{}
	ended   time.Time
	result  Result
	grant   source.Grant
	err     error
}

// Option configures Flows.
type Option interface {
	apply(*Flows)
}

type redactorOption struct{ r Redactor }

func (o redactorOption) apply(f *Flows) { f.redactor = o.r }

// WithRedactor makes the codes, verifiers and tokens of sign-ins known to r.
func WithRedactor(r Redactor) Option { return redactorOption{r: r} }

type clientOption struct{ c *http.Client }

func (o clientOption) apply(f *Flows) { f.client = o.c }

// WithHTTPClient sets the client of the token requests.
func WithHTTPClient(c *http.Client) Option { return clientOption{c: c} }

// NewFlows runs sign-ins for the providers of reg, whose runtimes it looks
// up when a sign-in starts.
func NewFlows(reg *source.Registry, opts ...Option) *Flows {
	f := &Flows{
		reg:       reg,
		redactor:  creds.NewRedactor(),
		client:    &http.Client{Timeout: 30 * time.Second},
		now:       time.Now,
		waitLimit: waitLimit,
		grantLife: grantLife,
		flows:     make(map[string]*flow),
	}
	for _, o := range opts {
		o.apply(f)
	}
	return f
}

// Request starts a sign-in.
type Request struct {
	Provider source.Provider
	// Settings are the normalized settings of the draft.
	Settings json.RawMessage
	// Mode is "" for the provider's preferred one.
	Mode source.SignInMode
	// ConnID is the saved connection being edited, "" for a new one.
	ConnID string
}

// Started is a sign-in waiting for the user.
type Started struct {
	ID    string
	URL   string
	Modes []source.SignInMode
	// ExpiresAt is when it stops waiting.
	ExpiresAt time.Time
}

// Result is a finished sign-in.
type Result struct {
	Account  string
	Provider source.Provider
	ConnID   string
	// Settings are those of the draft with the grant's at the top level.
	Settings json.RawMessage
}

// Start begins a sign-in: in the browser mode it listens on 127.0.0.1 for
// the redirect. The URL is what the user opens.
func (f *Flows) Start(req Request) (Started, error) {
	p := req.Provider
	rt, _ := f.reg.Runtime(p.Kind())
	sr, ok := rt.(source.SignInRuntime)
	if !ok {
		return Started{}, rpc.InvalidParamsf("provider %s has no sign-in", p.ID())
	}
	cfg, err := sr.SignIn(p, req.Settings)
	if err != nil {
		return Started{}, err
	}
	for _, e := range []string{cfg.AuthURL, cfg.TokenURL} {
		if err := checkEndpoint(e); err != nil {
			return Started{}, rpc.Errorf(rpc.KindInternal, "provider %s: %v", p.ID(), err)
		}
	}
	modes := slices.Clone(cfg.Modes)
	if len(modes) == 0 {
		modes = []source.SignInMode{source.SignInBrowser}
	}
	mode := req.Mode
	if mode == "" {
		mode = modes[0]
	}
	if !slices.Contains(modes, mode) {
		return Started{}, rpc.InvalidParamsf("provider %s cannot sign in in mode %q", p.ID(), mode)
	}
	fl := &flow{
		id:       "si_" + randomHex(16),
		provider: p,
		rt:       sr,
		connID:   req.ConnID,
		settings: req.Settings,
		verifier: oauth2.GenerateVerifier(),
		state:    randomToken(32),
		done:     make(chan struct{}),
	}
	f.redactor.Add(creds.NewSecret(fl.verifier))
	redirect := ""
	var ln net.Listener
	if mode == source.SignInBrowser {
		if ln, err = listen(cfg.LoopbackPorts); err != nil {
			return Started{}, rpc.Errorf(rpc.KindInternal, "listen for the sign-in: %v", err)
		}
		fl.path = "/cb/" + randomToken(16)
		redirect = fmt.Sprintf("http://%s%s", ln.Addr().String(), fl.path)
	}
	fl.conf = config(cfg, redirect)
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(fl.verifier)}
	for _, k := range slices.Sorted(maps.Keys(cfg.Params)) {
		opts = append(opts, oauth2.SetAuthURLParam(k, cfg.Params[k]))
	}
	authURL := fl.conf.AuthCodeURL(fl.state, opts...)

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		if ln != nil {
			_ = ln.Close()
		}
		return Started{}, rpc.Errorf(rpc.KindCanceled, "the backend is shutting down")
	}
	f.sweepLocked()
	f.evictLocked()
	f.seq++
	fl.seq = f.seq
	f.flows[fl.id] = fl
	if ln != nil {
		fl.ln = ln
		fl.srv = &http.Server{Handler: f.callback(fl), ReadHeaderTimeout: 10 * time.Second}
		// One answer per connection: nothing stays open once the flow ends.
		fl.srv.SetKeepAlivesEnabled(false)
		srv := fl.srv
		f.wg.Go(func() { _ = srv.Serve(ln) })
	}
	fl.timer = time.AfterFunc(f.waitLimit, func() {
		f.end(fl, coded(rpc.KindCanceled, source.ProblemSignInTimedOut,
			"the sign-in was not finished in %s", f.waitLimit))
	})
	return Started{ID: fl.id, URL: authURL, Modes: modes, ExpiresAt: f.now().Add(f.waitLimit).UTC()}, nil
}

// Wait waits until the sign-in ends; ctx ends only the waiting.
func (f *Flows) Wait(ctx context.Context, id string) (Result, error) {
	fl, err := f.lookup(id)
	if err != nil {
		return Result{}, err
	}
	select {
	case <-fl.done:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	return f.outcome(fl)
}

// Complete finishes a sign-in with the code the user pasted: the code
// alone, or the whole address the browser was sent to.
func (f *Flows) Complete(ctx context.Context, id, code string) (Result, error) {
	fl, err := f.lookup(id)
	if err != nil {
		return Result{}, err
	}
	code = strings.TrimSpace(code)
	if u, err := url.Parse(code); err == nil && u.Scheme != "" && u.RawQuery != "" {
		q := u.Query()
		if !sameState(q.Get("state"), fl.state) {
			return Result{}, rpc.InvalidParamsf("the address is not the one of this sign-in")
		}
		code = q.Get("code")
	}
	if code == "" {
		return Result{}, rpc.InvalidParamsf("code is required")
	}
	f.exchange(fl, code)
	select {
	case <-fl.done:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	return f.outcome(fl)
}

// Cancel ends a sign-in and forgets it; an unknown one is fine.
func (f *Flows) Cancel(id string) {
	f.mu.Lock()
	fl, ok := f.flows[id]
	delete(f.flows, id)
	f.mu.Unlock()
	if ok {
		f.end(fl, rpc.Errorf(rpc.KindCanceled, "the sign-in was canceled"))
	}
}

// Grant is the result of a finished sign-in of the provider (conn.Grants);
// false for one unknown, unfinished, failed, expired or of another
// provider.
func (f *Flows) Grant(id, provider string) (source.Grant, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sweepLocked()
	fl, ok := f.flows[id]
	if !ok || !isDone(fl) || fl.err != nil || fl.provider.ID() != provider {
		return source.Grant{}, false
	}
	g := fl.grant
	g.Secrets, g.Settings = maps.Clone(g.Secrets), maps.Clone(g.Settings)
	return g, true
}

// Consume forgets a grant a saved connection took.
func (f *Flows) Consume(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.flows, id)
}

// Close ends every sign-in and waits for the listeners.
func (f *Flows) Close() {
	f.mu.Lock()
	f.closed = true
	all := slices.Collect(maps.Values(f.flows))
	f.flows = map[string]*flow{}
	f.mu.Unlock()
	for _, fl := range all {
		f.end(fl, rpc.Errorf(rpc.KindCanceled, "the backend is shutting down"))
		if fl.srv != nil {
			_ = fl.srv.Close()
		}
	}
	f.wg.Wait()
}

func (f *Flows) lookup(id string) (*flow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sweepLocked()
	fl, ok := f.flows[id]
	if !ok {
		return nil, staleError(id)
	}
	return fl, nil
}

func (f *Flows) outcome(fl *flow) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fl.result, fl.err
}

// callback answers the redirect of the browser mode: only a GET of the
// flow's path with its state counts; another state is refused and the
// sign-in waits on (any program here could send one).
func (f *Flows) callback(fl *flow) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != fl.path {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if !sameState(q.Get("state"), fl.state) {
			page(w, http.StatusBadRequest, "This answer does not belong to the sign-in.")
			return
		}
		if e := q.Get("error"); e != "" {
			f.end(fl, refusal(e, q.Get("error_description")))
			page(w, http.StatusOK, "The sign-in was refused. You can close this window.")
			return
		}
		code := q.Get("code")
		if code == "" {
			page(w, http.StatusBadRequest, "The answer has no code.")
			return
		}
		f.exchange(fl, code)
		<-fl.done
		if _, err := f.outcome(fl); err != nil {
			page(w, http.StatusOK, "The sign-in failed. Octobucket says why.")
			return
		}
		page(w, http.StatusOK, "Signed in. You can close this window and return to Octobucket.")
	})
}

// exchange trades the first code of a flow for tokens and the kind's grant;
// a later code changes nothing.
func (f *Flows) exchange(fl *flow, code string) {
	f.mu.Lock()
	if fl.claimed || isDone(fl) {
		f.mu.Unlock()
		return
	}
	fl.claimed = true
	ctx, cancel := context.WithTimeout(context.Background(), exchangeTimeout)
	fl.cancel = cancel
	f.mu.Unlock()
	defer cancel()
	f.redactor.Add(creds.NewSecret(code))
	if fl.ln != nil {
		// A code came: no other is listened for.
		_ = fl.ln.Close()
	}

	ctx = context.WithValue(ctx, oauth2.HTTPClient, f.client)
	t, err := fl.conf.Exchange(ctx, code, oauth2.VerifierOption(fl.verifier))
	if err != nil {
		f.end(fl, serviceError(source.ProblemSignInFailed, err))
		return
	}
	tok := fromOAuth2(t)
	f.redactor.Add(tok.AccessToken)
	f.redactor.Add(tok.RefreshToken)
	g, err := fl.rt.SignedIn(ctx, fl.provider, fl.settings, tok)
	if err != nil {
		var re *rpc.Error
		if !errors.As(err, &re) {
			re = coded(rpc.KindAuth, source.ProblemSignInFailed, "%v", err).
				WithParams(map[string]any{"message": err.Error()})
		}
		f.end(fl, re)
		return
	}
	for _, s := range g.Secrets {
		f.redactor.Add(s)
	}
	settings, err := source.WithTopSettings(fl.settings, g.Settings)
	if err != nil {
		f.end(fl, err)
		return
	}
	f.finish(fl, g, Result{Account: g.Account, Provider: fl.provider, ConnID: fl.connID, Settings: settings})
}

func (f *Flows) finish(fl *flow, g source.Grant, res Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if isDone(fl) {
		return
	}
	fl.grant, fl.result = g, res
	f.closeLocked(fl)
}

// end ends a flow that has not ended with err.
func (f *Flows) end(fl *flow, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.endLocked(fl, err)
}

func (f *Flows) endLocked(fl *flow, err error) {
	if isDone(fl) {
		return
	}
	fl.err = err
	if fl.cancel != nil {
		fl.cancel()
	}
	f.closeLocked(fl)
}

func (f *Flows) closeLocked(fl *flow) {
	fl.ended = f.now()
	if fl.timer != nil {
		fl.timer.Stop()
	}
	if fl.ln != nil {
		// Not srv.Close: the handler that ends the flow is still answering;
		// without keep-alives its connection closes after the answer.
		_ = fl.ln.Close()
	}
	close(fl.done)
}

// sweepLocked forgets the flows that ended longer than grantLife ago.
func (f *Flows) sweepLocked() {
	now := f.now()
	for id, fl := range f.flows {
		if isDone(fl) && now.Sub(fl.ended) > f.grantLife {
			delete(f.flows, id)
		}
	}
}

// evictLocked cancels the oldest flows still waiting, so that one more fits.
func (f *Flows) evictLocked() {
	var pending []*flow
	for _, fl := range f.flows {
		if !isDone(fl) {
			pending = append(pending, fl)
		}
	}
	slices.SortFunc(pending, func(a, b *flow) int { return a.seq - b.seq })
	for len(pending) >= maxPending {
		fl := pending[0]
		pending = pending[1:]
		delete(f.flows, fl.id)
		f.endLocked(fl, rpc.Errorf(rpc.KindCanceled, "a newer sign-in replaced this one"))
	}
}

func isDone(fl *flow) bool {
	select {
	case <-fl.done:
		return true
	default:
		return false
	}
}

func refusal(code, description string) *rpc.Error {
	if code == "access_denied" {
		return coded(rpc.KindAuth, source.ProblemSignInDenied, "the sign-in was refused at the service")
	}
	msg := code
	if description != "" {
		msg = description
	}
	return coded(rpc.KindAuth, source.ProblemSignInFailed, "the service refused the sign-in: %s", msg).
		WithParams(map[string]any{"message": msg})
}

// listen opens the redirect listener on 127.0.0.1 (an IP literal, RFC 8252
// 7.3): on the first free registered port, or on any.
func listen(ports []int) (net.Listener, error) {
	if len(ports) == 0 {
		return net.Listen("tcp", "127.0.0.1:0")
	}
	var errs []error
	for _, p := range ports {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			return ln, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

func sameState(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func page(w http.ResponseWriter, status int, text string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<!doctype html><html><head><meta charset="utf-8"><title>Octobucket</title></head>`+
		`<body><p>`+text+`</p></body></html>`)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
