package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// memConns is one saved connection with a token, read and replaced as
// conn.Manager does it.
type memConns struct {
	mu       sync.Mutex
	token    creds.Secret
	replaces int
	// before runs inside ReplaceSecrets before the comparison: another
	// writer that comes first.
	before func()
}

func (m *memConns) Saved(id string) (source.Target, error) { return source.Target{ConnID: id}, nil }

func (m *memConns) Target(_ context.Context, id string) (source.Target, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return source.Target{ConnID: id, Secrets: map[string]creds.Secret{"token": m.token}}, nil
}

func (m *memConns) ReplaceSecrets(_ context.Context, _ string, prev, next map[string]creds.Secret) error {
	if m.before != nil {
		m.before()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev["token"].Reveal() != m.token.Reveal() {
		return source.ErrSecretsChanged
	}
	m.token = next["token"]
	m.replaces++
	return nil
}

func (m *memConns) set(tok source.Token) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.token = TokenSecret(tok)
}

func (m *memConns) current(t *testing.T) source.Token {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	tok, err := ParseToken(m.token)
	if err != nil {
		t.Fatalf("ParseToken: %v", err)
	}
	return tok
}

// refresher is a token endpoint that rotates refresh tokens and counts the
// refreshes; one that is not current is invalid_grant.
type refresher struct {
	*httptest.Server

	mu      sync.Mutex
	current string
	count   atomic.Int32
	delay   time.Duration
}

func newRefresher(t *testing.T, current string) *refresher {
	t.Helper()
	r := &refresher{current: current}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = req.ParseForm()
		time.Sleep(r.delay)
		r.mu.Lock()
		ok := req.PostForm.Get("grant_type") == "refresh_token" && req.PostForm.Get("refresh_token") == r.current
		n := r.count.Add(1)
		r.current = "refresh-" + string(rune('a'+n))
		next := r.current
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access-" + next, "token_type": "bearer", "refresh_token": next, "expires_in": 3600,
		})
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *refresher) config() source.SignIn {
	return source.SignIn{AuthURL: r.URL + "/authorize", TokenURL: r.URL + "/token", ClientID: "client"}
}

func token(access, refresh string, expiry time.Time) source.Token {
	return source.Token{AccessToken: creds.NewSecret(access), RefreshToken: creds.NewSecret(refresh), Expiry: expiry}
}

func TestFreshRefreshesOnceForManyCallers(t *testing.T) {
	r := newRefresher(t, "refresh-0")
	r.delay = 50 * time.Millisecond
	conns := &memConns{}
	conns.set(token("access-0", "refresh-0", time.Now().Add(-time.Minute)))
	tokens := NewTokens(conns, conns)
	tg, _ := conns.Target(t.Context(), "c1")

	var wg sync.WaitGroup
	got := make(chan string, 8)
	for range 8 {
		wg.Go(func() {
			tok, err := tokens.Fresh(t.Context(), tg, "token", r.config(), false)
			if err != nil {
				t.Errorf("Fresh: %v", err)
				return
			}
			got <- tok.AccessToken.Reveal()
		})
	}
	wg.Wait()
	close(got)
	for access := range got {
		if access != "access-refresh-b" {
			t.Errorf("Fresh() = %s, want the one refreshed token", access)
		}
	}
	if n := r.count.Load(); n != 1 || conns.replaces != 1 {
		t.Errorf("refreshes = %d, writes = %d; want one of each", n, conns.replaces)
	}
	if cur := conns.current(t); cur.RefreshToken.Reveal() != "refresh-b" || cur.Expiry.Before(time.Now()) {
		t.Errorf("stored token = %+v, want the rotated one", cur)
	}

	// A caller with the old token after the refresh takes the stored one.
	if tok, err := tokens.Fresh(t.Context(), tg, "token", r.config(), true); err != nil ||
		tok.AccessToken.Reveal() != "access-refresh-b" || r.count.Load() != 1 {
		t.Errorf("Fresh(force, an old token) = %v, %v; want the stored one without a refresh", tok.AccessToken.Reveal(), err)
	}
	// Forced with the current token: refreshed although valid.
	tg, _ = conns.Target(t.Context(), "c1")
	if tok, err := tokens.Fresh(t.Context(), tg, "token", r.config(), true); err != nil || r.count.Load() != 2 ||
		tok.AccessToken.Reveal() == "access-refresh-b" {
		t.Errorf("Fresh(force) = %v, %v after %d refreshes; want a new token", tok.AccessToken.Reveal(), err, r.count.Load())
	}
}

func TestFreshLeavesValidTokensAlone(t *testing.T) {
	r := newRefresher(t, "refresh-0")
	conns := &memConns{}
	conns.set(token("access-0", "refresh-0", time.Now().Add(2*time.Minute)))
	tg, _ := conns.Target(t.Context(), "c1")
	tests := []struct {
		name       string
		giveMargin time.Duration
		wantCount  int32
	}{
		{name: "valid beyond the margin", giveMargin: time.Minute, wantCount: 0},
		{name: "valid within the margin", giveMargin: 3 * time.Minute, wantCount: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := r.count.Load()
			if _, err := NewTokens(conns, conns, WithMargin(tt.giveMargin)).Fresh(t.Context(), tg, "token", r.config(), false); err != nil {
				t.Fatalf("Fresh: %v", err)
			}
			if got := r.count.Load() - before; got != tt.wantCount {
				t.Errorf("refreshes = %d, want %d", got, tt.wantCount)
			}
		})
	}
}

func TestFreshLosesToAnotherWriter(t *testing.T) {
	r := newRefresher(t, "refresh-0")
	conns := &memConns{}
	conns.set(token("access-0", "refresh-0", time.Now().Add(-time.Minute)))
	user := token("access-user", "refresh-user", time.Now().Add(time.Hour))
	conns.before = func() {
		conns.before = nil
		conns.set(user)
	}
	tg, _ := conns.Target(t.Context(), "c1")
	tok, err := NewTokens(conns, conns).Fresh(t.Context(), tg, "token", r.config(), false)
	if err != nil {
		t.Fatalf("Fresh: %v", err)
	}
	if tok.AccessToken.Reveal() != "access-user" || conns.current(t).AccessToken.Reveal() != "access-user" {
		t.Errorf("Fresh() = %s, stored %s; want the user's token to stay", tok.AccessToken.Reveal(),
			conns.current(t).AccessToken.Reveal())
	}
}

func TestFreshRefusedRefreshIsSignInExpired(t *testing.T) {
	r := newRefresher(t, "refresh-other")
	conns := &memConns{}
	conns.set(token("access-0", "refresh-0", time.Now().Add(-time.Minute)))
	tg, _ := conns.Target(t.Context(), "c1")
	_, err := NewTokens(conns, conns).Fresh(t.Context(), tg, "token", r.config(), false)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Kind() != rpc.KindAuth || re.Data.Detail != source.ProblemSignInExpired {
		t.Errorf("Fresh(refused) = %v, want auth / signInExpired", err)
	}
	if conns.replaces != 0 {
		t.Errorf("writes = %d, want none", conns.replaces)
	}
}

func TestFreshKeepsADraftInMemory(t *testing.T) {
	r := newRefresher(t, "refresh-0")
	conns := &memConns{}
	tg := source.Target{Secrets: map[string]creds.Secret{
		"token": TokenSecret(token("access-0", "refresh-0", time.Now().Add(-time.Minute))),
	}}
	tok, err := NewTokens(conns, conns).Fresh(t.Context(), tg, "token", r.config(), false)
	if err != nil || tok.AccessToken.Reveal() != "access-refresh-b" || conns.replaces != 0 {
		t.Errorf("Fresh(draft) = %v, %v with %d writes; want a new token, nothing written", tok.AccessToken.Reveal(), err,
			conns.replaces)
	}
}
