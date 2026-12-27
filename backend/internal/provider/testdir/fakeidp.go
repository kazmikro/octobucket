package testdir

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// fakeClientID is the client testsignin is registered as at the fake.
const fakeClientID = "octobucket-test"

// fakeIdP is an authorization server on 127.0.0.1 for testsignin (debug
// only): /authorize answers at once, as if the user had signed in as
// ?account= (default ann) or refused (?deny=1); /token checks the PKCE
// verifier, issues tokens that live for lifetime and rotates the refresh
// token on every refresh; /userinfo says who an access token belongs to.
// It starts on first use.
type fakeIdP struct {
	lifetime time.Duration
	// delay holds every refresh back, so a test can act while one runs.
	delay time.Duration

	startOnce sync.Once
	startErr  error
	base      string
	srv       *http.Server
	served    chan struct{}

	mu        sync.Mutex
	codes     map[string]fakeCode
	access    map[string]fakeAccess
	refresh   map[string]string // refresh token → account
	refreshes int
}

type fakeCode struct {
	account   string
	challenge string
	redirect  string
}

type fakeAccess struct {
	account string
	expires time.Time
}

func newFakeIdP(lifetime, delay time.Duration) *fakeIdP {
	if lifetime <= 0 {
		lifetime = time.Hour
	}
	return &fakeIdP{
		lifetime: lifetime,
		delay:    delay,
		codes:    make(map[string]fakeCode),
		access:   make(map[string]fakeAccess),
		refresh:  make(map[string]string),
	}
}

// url is the address of the server, started on the first call.
func (f *fakeIdP) url() (string, error) {
	f.startOnce.Do(func() {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			f.startErr = err
			return
		}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /authorize", f.authorize)
		mux.HandleFunc("POST /token", f.token)
		mux.HandleFunc("GET /userinfo", f.userinfo)
		f.base = "http://" + ln.Addr().String()
		f.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		f.served = make(chan struct{})
		go func() {
			defer close(f.served)
			_ = f.srv.Serve(ln)
		}()
	})
	return f.base, f.startErr
}

func (f *fakeIdP) close() error {
	if f.srv == nil {
		return nil
	}
	err := f.srv.Close()
	<-f.served
	return err
}

func (f *fakeIdP) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != fakeClientID || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	redirect := q.Get("redirect_uri")
	if redirect != "" && !strings.HasPrefix(redirect, "http://127.0.0.1:") {
		http.Error(w, "redirect_uri not registered", http.StatusBadRequest)
		return
	}
	back := func(params url.Values) {
		params.Set("state", q.Get("state"))
		http.Redirect(w, r, redirect+"?"+params.Encode(), http.StatusFound)
	}
	if q.Get("deny") != "" {
		if redirect == "" {
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		back(url.Values{"error": {"access_denied"}})
		return
	}
	account := q.Get("account")
	if account == "" {
		account = "ann"
	}
	code := fakeRandom()
	f.mu.Lock()
	f.codes[code] = fakeCode{account: account, challenge: q.Get("code_challenge"), redirect: redirect}
	f.mu.Unlock()
	if redirect == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<p>Paste this code into Octobucket: <code id="code">%s</code></p>`, html.EscapeString(code))
		return
	}
	back(url.Values{"code": {code}})
}

func (f *fakeIdP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.PostForm.Get("client_id") != fakeClientID {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		f.exchange(w, r.PostForm)
	case "refresh_token":
		if f.delay > 0 {
			time.Sleep(f.delay)
		}
		f.renew(w, r.PostForm.Get("refresh_token"))
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

func (f *fakeIdP) exchange(w http.ResponseWriter, form url.Values) {
	code := form.Get("code")
	f.mu.Lock()
	c, ok := f.codes[code]
	delete(f.codes, code)
	f.mu.Unlock()
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	switch {
	case !ok, c.redirect != form.Get("redirect_uri"),
		base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge:
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	f.issue(w, c.account)
}

// renew rotates: the refresh token sent is spent, a new one comes back.
func (f *fakeIdP) renew(w http.ResponseWriter, token string) {
	f.mu.Lock()
	account, ok := f.refresh[token]
	delete(f.refresh, token)
	if ok {
		f.refreshes++
	}
	f.mu.Unlock()
	if !ok {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	f.issue(w, account)
}

func (f *fakeIdP) issue(w http.ResponseWriter, account string) {
	access, refresh := "fake-access-"+fakeRandom(), "fake-refresh-"+fakeRandom()
	f.mu.Lock()
	f.access[access] = fakeAccess{account: account, expires: time.Now().Add(f.lifetime)}
	f.refresh[refresh] = account
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": access, "token_type": "bearer", "refresh_token": refresh,
		"expires_in": max(1, int(f.lifetime.Seconds())),
	})
}

func (f *fakeIdP) userinfo(w http.ResponseWriter, r *http.Request) {
	account, err := f.owner(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(fakeAccount(account))
}

// owner is the account of a valid access token.
func (f *fakeIdP) owner(token string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.access[token]
	switch {
	case !ok:
		return "", errors.New("unknown access token")
	case time.Now().After(a.expires):
		return "", errors.New("the access token expired")
	}
	return a.account, nil
}

// revoke makes every token issued so far invalid.
func (f *fakeIdP) revoke() {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.access)
	clear(f.refresh)
}

func (f *fakeIdP) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

type accountInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func fakeAccount(account string) accountInfo {
	return accountInfo{ID: "id-" + account, Name: fmt.Sprintf("%s <%s@example.com>", account, account)}
}

func oauthError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func fakeRandom() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
