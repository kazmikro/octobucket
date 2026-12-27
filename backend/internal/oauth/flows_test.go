package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// The fakes of these tests: one kind, one provider, a runtime that signs
// in to an authorization server on httptest.

type fakeKind struct{}

func (fakeKind) ID() source.KindID                                                 { return "fake" }
func (fakeKind) SecretNames() []string                                             { return []string{"token"} }
func (fakeKind) Describe(source.Provider) source.Form                              { return source.Form{} }
func (fakeKind) Normalize(source.Provider, *source.Draft, source.SecretMode) error { return nil }
func (fakeKind) Summary(source.Provider, json.RawMessage) string                   { return "" }
func (fakeKind) StorageKey(source.Provider, json.RawMessage) string {
	return ""
}
func (fakeKind) StorageRoot(source.Provider, json.RawMessage) string { return "" }
func (fakeKind) NormalizePrefix(p string) (string, error)            { return p, nil }

type fakeProvider struct{ id string }

func (p fakeProvider) ID() string             { return p.id }
func (fakeProvider) Kind() source.KindID      { return "fake" }
func (fakeProvider) Info() source.Info        { return source.Info{} }
func (fakeProvider) Matrix() []source.Feature { return nil }

type fakeRuntime struct {
	server *authServer
	modes  []source.SignInMode
}

func (fakeRuntime) Test(context.Context, source.Target) (source.TestResult, error) {
	return source.TestResult{}, nil
}

func (fakeRuntime) Remote(context.Context, source.Target, source.Location) (source.Remote, error) {
	return source.Remote{}, nil
}

func (r fakeRuntime) SignIn(source.Provider, json.RawMessage) (source.SignIn, error) {
	return source.SignIn{
		AuthURL: r.server.URL + "/authorize", TokenURL: r.server.tokenURL(), ClientID: "client",
		Params: map[string]string{"token_access_type": "offline"}, Modes: r.modes,
	}, nil
}

func (fakeRuntime) SignedIn(_ context.Context, _ source.Provider, _ json.RawMessage, tok source.Token) (source.Grant, error) {
	return source.Grant{
		Secrets:  map[string]creds.Secret{"token": TokenSecret(tok)},
		Settings: map[string]any{"account": "ann"},
		Account:  "Ann",
	}, nil
}

// authServer issues one code per authorization and checks the PKCE
// verifier of the exchange.
type authServer struct {
	*httptest.Server

	token string // the token URL, if not the server's own

	mu        sync.Mutex
	challenge map[string]string // code → challenge
	refuse    string            // the error of every exchange, if set
}

func newAuthServer(t *testing.T) *authServer {
	t.Helper()
	a := &authServer{challenge: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code := "code-" + q.Get("state")[:8]
		a.mu.Lock()
		a.challenge[code] = q.Get("code_challenge")
		a.mu.Unlock()
		if q.Get("token_access_type") != "offline" || q.Get("code_challenge_method") != "S256" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if q.Get("redirect_uri") == "" {
			_, _ = w.Write([]byte(code))
			return
		}
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(),
			http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		a.mu.Lock()
		challenge, ok := a.challenge[r.PostForm.Get("code")]
		delete(a.challenge, r.PostForm.Get("code"))
		refuse := a.refuse
		a.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		w.Header().Set("Content-Type", "application/json")
		if refuse != "" || !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge ||
			r.PostForm.Get("client_id") != "client" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": refuse})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access-" + r.PostForm.Get("code"), "token_type": "bearer",
			"refresh_token": "refresh-" + r.PostForm.Get("code"), "expires_in": 3600,
		})
	})
	a.Server = httptest.NewServer(mux)
	t.Cleanup(a.Close)
	return a
}

func (a *authServer) tokenURL() string {
	if a.token != "" {
		return a.token
	}
	return a.URL + "/token"
}

func newFlows(t *testing.T, modes ...source.SignInMode) (*Flows, *authServer, source.Provider) {
	t.Helper()
	p := fakeProvider{id: "fake"}
	reg, err := source.NewRegistry([]source.Kind{fakeKind{}}, p, fakeProvider{id: "other"})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	a := newAuthServer(t)
	if err := reg.SetRuntime("fake", fakeRuntime{server: a, modes: modes}); err != nil {
		t.Fatalf("SetRuntime: %v", err)
	}
	f := NewFlows(reg)
	t.Cleanup(f.Close)
	return f, a, p
}

// noRedirects is a browser that shows where it would go instead of going.
var noRedirects = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

// authorize opens the URL of a sign-in and returns where the service
// sends the browser back.
func authorize(t *testing.T, authURL string) *url.URL {
	t.Helper()
	resp, err := noRedirects.Get(authURL)
	if err != nil {
		t.Fatalf("GET %s: %v", authURL, err)
	}
	resp.Body.Close()
	back, err := resp.Location()
	if err != nil {
		t.Fatalf("GET %s: %s, want a redirect: %v", authURL, resp.Status, err)
	}
	return back
}

func get(t *testing.T, u string) int {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func detailOf(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) && re.Data != nil {
		return re.Data.Kind + "/" + re.Data.Detail
	}
	return ""
}

func TestBrowserSignIn(t *testing.T) {
	f, _, p := newFlows(t)
	st, err := f.Start(Request{Provider: p, Settings: json.RawMessage(`{"root":"/x"}`), ConnID: "c1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !strings.HasPrefix(st.ID, "si_") || st.ExpiresAt.Before(time.Now().Add(9*time.Minute)) {
		t.Errorf("Start() = %+v, want an id si_… waiting for 10 minutes", st)
	}
	back := authorize(t, st.URL)
	if back.Host[:len("127.0.0.1:")] != "127.0.0.1:" || !strings.HasPrefix(back.Path, "/cb/") {
		t.Fatalf("redirect = %s, want http://127.0.0.1:<port>/cb/…", back)
	}

	// Another state is refused, and the sign-in waits on.
	forged := *back
	q := forged.Query()
	q.Set("state", "forged")
	forged.RawQuery = q.Encode()
	if got := get(t, forged.String()); got != http.StatusBadRequest {
		t.Errorf("GET with another state = %d, want 400", got)
	}
	if _, ok := f.Grant(st.ID, "fake"); ok {
		t.Errorf("Grant() before the redirect = ok, want none")
	}

	if got := get(t, back.String()); got != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", back, got)
	}
	res, err := f.Wait(t.Context(), st.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if res.Account != "Ann" || res.ConnID != "c1" || string(res.Settings) != `{"account":"ann","root":"/x"}` {
		t.Errorf("Wait() = %+v, want Ann for c1 with the grant's settings", res)
	}
	// The first right answer closed the listener: nothing is taken twice.
	if _, err := http.Get(back.String()); err == nil {
		t.Errorf("GET %s after the sign-in succeeded, want the listener closed", back)
	}
	g, ok := f.Grant(st.ID, "fake")
	if !ok {
		t.Fatalf("Grant() = none, want the grant")
	}
	tok, err := ParseToken(g.Secrets["token"])
	if err != nil || !strings.HasPrefix(tok.AccessToken.Reveal(), "access-code-") || tok.RefreshToken.IsEmpty() {
		t.Errorf("token = %+v, %v; want the tokens of the exchange", tok, err)
	}
	if _, ok := f.Grant(st.ID, "other"); ok {
		t.Errorf("Grant(another provider) = ok, want none")
	}
	f.Consume(st.ID)
	if _, ok := f.Grant(st.ID, "fake"); ok {
		t.Errorf("Grant() after Consume = ok, want none")
	}
	if _, err := f.Wait(t.Context(), st.ID); detailOf(err) != "validation/"+source.ProblemSignInStale {
		t.Errorf("Wait() after Consume = %v, want signInStale", err)
	}
}

func TestSignInRefusals(t *testing.T) {
	tests := []struct {
		name       string
		giveAnswer func(back *url.URL) url.Values
		giveRefuse string
		wantDetail string
		wantParams map[string]any
	}{
		{name: "denied", giveAnswer: func(*url.URL) url.Values { return url.Values{"error": {"access_denied"}} },
			wantDetail: rpc.KindAuth + "/" + source.ProblemSignInDenied},
		{name: "error of the service",
			giveAnswer: func(*url.URL) url.Values {
				return url.Values{"error": {"server_error"}, "error_description": {"try later"}}
			},
			wantDetail: rpc.KindAuth + "/" + source.ProblemSignInFailed, wantParams: map[string]any{"message": "try later"}},
		{name: "code refused", giveAnswer: func(back *url.URL) url.Values { return url.Values{"code": {back.Query().Get("code")}} },
			giveRefuse: "the code expired", wantDetail: rpc.KindAuth + "/" + source.ProblemSignInFailed,
			wantParams: map[string]any{"message": "the code expired"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, a, p := newFlows(t)
			a.refuse = tt.giveRefuse
			st, err := f.Start(Request{Provider: p})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			back := authorize(t, st.URL)
			answer := tt.giveAnswer(back)
			answer.Set("state", back.Query().Get("state"))
			back.RawQuery = answer.Encode()
			if got := get(t, back.String()); got != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", back, got)
			}
			_, err = f.Wait(t.Context(), st.ID)
			if detailOf(err) != tt.wantDetail {
				t.Fatalf("Wait() = %v, want %s", err, tt.wantDetail)
			}
			if tt.wantParams != nil && rpc.AsError(err).Data.Params["message"] != tt.wantParams["message"] {
				t.Errorf("Wait() params = %v, want %v", rpc.AsError(err).Data.Params, tt.wantParams)
			}
			if _, ok := f.Grant(st.ID, "fake"); ok {
				t.Errorf("Grant() after a refusal = ok, want none")
			}
		})
	}
}

func TestCodeSignIn(t *testing.T) {
	f, _, p := newFlows(t, source.SignInBrowser, source.SignInCode)
	st, err := f.Start(Request{Provider: p, Mode: source.SignInCode})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	u, _ := url.Parse(st.URL)
	if u.Query().Has("redirect_uri") || len(st.Modes) != 2 {
		t.Errorf("Start(code) = %+v, want no redirect and both modes", st)
	}
	resp, err := http.Get(st.URL)
	if err != nil {
		t.Fatalf("GET %s: %v", st.URL, err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read %s: %v", st.URL, err)
	}

	// Waiting ends with the code pasted elsewhere; a canceled wait does not
	// end the sign-in.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.Wait(ctx, st.ID); !errors.Is(err, context.Canceled) {
		t.Errorf("Wait(canceled) = %v, want context.Canceled", err)
	}
	waited := make(chan error, 1)
	go func() {
		_, err := f.Wait(t.Context(), st.ID)
		waited <- err
	}()
	if _, err := f.Complete(t.Context(), st.ID, "http://127.0.0.1/cb/x?state=wrong&code=x"); detailOf(err) != rpc.KindInvalidParams+"/" {
		t.Errorf("Complete(an address of another sign-in) = %v, want invalidParams", err)
	}
	res, err := f.Complete(t.Context(), st.ID, "  "+string(body)+"\n")
	if err != nil || res.Account != "Ann" {
		t.Fatalf("Complete() = %+v, %v; want Ann", res, err)
	}
	if err := <-waited; err != nil {
		t.Errorf("Wait() = %v, want the same sign-in", err)
	}
	// A second code changes nothing.
	if res, err := f.Complete(t.Context(), st.ID, "another"); err != nil || res.Account != "Ann" {
		t.Errorf("Complete(again) = %+v, %v; want the first result", res, err)
	}
}

func TestSignInTimesOut(t *testing.T) {
	f, _, p := newFlows(t)
	f.waitLimit = 50 * time.Millisecond
	st, err := f.Start(Request{Provider: p})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	back := authorize(t, st.URL)
	if _, err := f.Wait(t.Context(), st.ID); detailOf(err) != rpc.KindCanceled+"/"+source.ProblemSignInTimedOut {
		t.Fatalf("Wait() = %v, want signInTimedOut", err)
	}
	if _, err := http.Get(back.String()); err == nil {
		t.Errorf("GET %s after the timeout succeeded, want the listener closed", back)
	}
}

func TestSignInLimits(t *testing.T) {
	f, a, p := newFlows(t)
	var ids []string
	for range maxPending + 1 {
		st, err := f.Start(Request{Provider: p})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		ids = append(ids, st.ID)
	}
	if _, err := f.Wait(t.Context(), ids[0]); err == nil || detailOf(err) == "" {
		t.Errorf("Wait(the oldest of %d) = %v, want it canceled", maxPending+1, err)
	}
	f.Cancel(ids[1])
	if _, err := f.Wait(t.Context(), ids[1]); detailOf(err) != "validation/"+source.ProblemSignInStale {
		t.Errorf("Wait(canceled) = %v, want signInStale", err)
	}

	if _, err := f.Start(Request{Provider: p, Mode: source.SignInCode}); detailOf(err) != rpc.KindInvalidParams+"/" {
		t.Errorf("Start(a mode the provider lacks) = %v, want invalidParams", err)
	}
	a.token = "http://example.com/token"
	if _, err := f.Start(Request{Provider: p}); err == nil {
		t.Errorf("Start(a token URL without TLS) = nil, want an error")
	}
}

func TestTokenSecretIsRclones(t *testing.T) {
	expiry := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	s := TokenSecret(source.Token{
		AccessToken: creds.NewSecret("a"), RefreshToken: creds.NewSecret("r"), Expiry: expiry,
	})
	const want = `{"access_token":"a","token_type":"Bearer","refresh_token":"r","expiry":"2026-11-22T12:00:00Z"}`
	if s.Reveal() != want {
		t.Errorf("TokenSecret() = %s, want %s", s.Reveal(), want)
	}
	tok, err := ParseToken(s)
	if err != nil || tok.AccessToken.Reveal() != "a" || tok.RefreshToken.Reveal() != "r" || !tok.Expiry.Equal(expiry) {
		t.Errorf("ParseToken() = %+v, %v; want the token back", tok, err)
	}
	if _, err := ParseToken(creds.NewSecret("plain")); err == nil {
		t.Errorf("ParseToken(not JSON) = nil error, want one")
	}
}
