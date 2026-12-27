//go:build integration

package itest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

// Signing in on testsignin (offered with -debug-api only): the backend runs
// the sign-in against a fake authorization server of the kind, this test
// plays the browser. No stand needed.

type signInStarted struct {
	SignInID  string   `json:"signInId"`
	URL       string   `json:"url"`
	Modes     []string `json:"modes"`
	ExpiresAt string   `json:"expiresAt"`
}

type signInResult struct {
	Account        string `json:"account"`
	AccountChanged bool   `json:"accountChanged"`
}

func signInDraft(root string) map[string]any {
	return map[string]any{"name": "signed", "provider": "testsignin", "settings": map[string]any{"root": root}}
}

func (b *Backend) startSignIn(t *testing.T, params map[string]any) signInStarted {
	t.Helper()
	var st signInStarted
	if err := b.Call(Ctx(t), "signin.start", params, &st); err != nil {
		t.Fatalf("signin.start: %v", err)
	}
	if !strings.HasPrefix(st.SignInID, "si_") || st.URL == "" {
		t.Fatalf("signin.start() = %+v, want an id and a URL", st)
	}
	return st
}

// browse opens a URL as a browser does, following redirects, and returns
// the page it ends on.
func browse(t *testing.T, u string) string {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", u, err)
	}
	return string(body)
}

func (b *Backend) waitSignIn(t *testing.T, id string) (signInResult, error) {
	t.Helper()
	var res signInResult
	err := b.Call(Ctx(t), "signin.wait", map[string]any{"signInId": id}, &res)
	return res, err
}

// signIn signs in as account through the browser mode and returns the id
// of the finished sign-in.
func (b *Backend) signIn(t *testing.T, params map[string]any, account string) (string, signInResult) {
	t.Helper()
	st := b.startSignIn(t, params)
	if page := browse(t, st.URL+"&account="+account); !strings.Contains(page, "Signed in") {
		t.Fatalf("the page after the redirect = %q, want it to say signed in", page)
	}
	res, err := b.waitSignIn(t, st.SignInID)
	if err != nil {
		t.Fatalf("signin.wait: %v", err)
	}
	return st.SignInID, res
}

// storedToken is the token of a connection in the keyring, tracked as a
// secret the logs must not show.
func (b *Backend) storedToken(t *testing.T, connID string) map[string]any {
	t.Helper()
	var dump map[string]string
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &dump); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	raw, ok := dump[connID+"/token"]
	if !ok {
		t.Fatalf("keyring = %v, want a token of %s", dump, connID)
	}
	var tok map[string]any
	if err := json.Unmarshal([]byte(raw), &tok); err != nil {
		t.Fatalf("token %s is not JSON: %v", raw, err)
	}
	for _, k := range []string{"access_token", "refresh_token"} {
		if s, _ := tok[k].(string); s != "" {
			b.TrackSecret(s)
		}
	}
	return tok
}

func TestTestsignin_SignInAndUse(t *testing.T) {
	b := StartBackend(t)
	root := t.TempDir()
	draft := signInDraft(root)

	// Without a sign-in the draft cannot be tested or saved.
	var resolved struct {
		Settings    map[string]any   `json:"settings"`
		FieldErrors []fieldErrorView `json:"fieldErrors"`
		Testable    bool             `json:"testable"`
	}
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": draft}, &resolved); err != nil {
		t.Fatalf("provider.resolve: %v", err)
	}
	if resolved.Testable || !cmp.Equal(resolved.FieldErrors, []fieldErrorView{{Field: "account", Reason: "signInRequired"}}) {
		t.Errorf("provider.resolve(no sign-in) = %+v, want signInRequired, not testable", resolved)
	}
	expectDetail(t, "connection.create(no sign-in)", b.Call(Ctx(t), "connection.create", draft, nil),
		rpc.KindValidation, "signInRequired")

	st := b.startSignIn(t, map[string]any{"draft": draft})
	if !cmp.Equal(st.Modes, []string{"browser", "code"}) || !strings.Contains(st.URL, "code_challenge_method=S256") ||
		!strings.Contains(st.URL, "redirect_uri=http%3A%2F%2F127.0.0.1%3A") {
		t.Errorf("signin.start() = %+v, want both modes and a PKCE request with a loopback redirect", st)
	}
	// $/cancelRequest ends the waiting, not the sign-in.
	ctx, cancel := context.WithTimeout(Ctx(t), 200*time.Millisecond)
	defer cancel()
	if err := b.Call(ctx, "signin.wait", map[string]any{"signInId": st.SignInID}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("signin.wait(canceled) = %v, want the deadline", err)
	}
	browse(t, st.URL)
	res, err := b.waitSignIn(t, st.SignInID)
	if err != nil || res != (signInResult{Account: "ann <ann@example.com>"}) {
		t.Fatalf("signin.wait() = %+v, %v; want ann", res, err)
	}

	draft["signIn"] = st.SignInID
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": draft}, &resolved); err != nil {
		t.Fatalf("provider.resolve(signed in): %v", err)
	}
	if !resolved.Testable || len(resolved.FieldErrors) != 0 || resolved.Settings["account"] != "ann <ann@example.com>" {
		t.Errorf("provider.resolve(signed in) = %+v, want the account and no problems", resolved)
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"draft": draft}, nil); err != nil {
		t.Fatalf("connection.test(signed in): %v", err)
	}
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", draft, &c); err != nil {
		t.Fatalf("connection.create(signed in): %v", err)
	}
	if tok := b.storedToken(t, c.ID); tok["token_type"] != "Bearer" || tok["expiry"] == nil {
		t.Errorf("stored token = %v, want rclone's shape", tok)
	}
	// Saving took the sign-in.
	expectDetail(t, "connection.create(the sign-in again)", b.Call(Ctx(t), "connection.create", draft, nil),
		rpc.KindValidation, "signInStale")

	// The token reaches the browser, transfers and jobs.
	up := filepath.Join(t.TempDir(), "up")
	writeTree(t, up, map[string]string{"a.txt": "alpha"})
	b.ftpUpload(t, c.ID, "in", up, "")
	if _, keys := b.ftpList(t, c.ID, "in/up/"); !cmp.Equal(keys, []string{"a.txt"}) {
		t.Errorf("object.list(in/up/) = %v, want a.txt", keys)
	}
	down := t.TempDir()
	j := b.createJob(t, "down", "copy", ftpEP(c.ID, "in"), local(down), nil)
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(copy from the signed-in folder) = %+v", got.Run)
	}
	if diff := cmp.Diff(map[string]string{"up/a.txt": "alpha"}, localTree(t, down)); diff != "" {
		t.Errorf("local folder after the copy mismatch (-want +got):\n%s", diff)
	}
}

func TestTestsignin_AnotherAccount(t *testing.T) {
	b := StartBackend(t)
	root := t.TempDir()
	draft := signInDraft(root)
	id, _ := b.signIn(t, map[string]any{"draft": draft}, "ann")
	draft["signIn"] = id
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", draft, &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	ann := b.storedToken(t, c.ID)

	// Signing in again to the saved connection: the same account is no
	// change, another one is.
	edit := signInDraft(root)
	edit["settings"].(map[string]any)["account"] = "ann <ann@example.com>"
	edit["settings"].(map[string]any)["accountId"] = "id-ann"
	if _, res := b.signIn(t, map[string]any{"id": c.ID, "draft": edit}, "ann"); res.AccountChanged {
		t.Errorf("signin.wait(the same account) = %+v, want no change", res)
	}
	bob, res := b.signIn(t, map[string]any{"id": c.ID, "draft": edit}, "bob")
	if res != (signInResult{Account: "bob <bob@example.com>", AccountChanged: true}) {
		t.Errorf("signin.wait(another account) = %+v, want bob, changed", res)
	}
	edit["id"], edit["signIn"] = c.ID, bob
	if err := b.Call(Ctx(t), "connection.update", edit, nil); err != nil {
		t.Fatalf("connection.update(signed in again): %v", err)
	}
	var saved struct {
		Settings map[string]any `json:"settings"`
	}
	if err := b.Call(Ctx(t), "connection.get", map[string]any{"id": c.ID}, &saved); err != nil {
		t.Fatalf("connection.get: %v", err)
	}
	if saved.Settings["account"] != "bob <bob@example.com>" || saved.Settings["accountId"] != "id-bob" {
		t.Errorf("settings after the update = %v, want bob's", saved.Settings)
	}
	if tok := b.storedToken(t, c.ID); tok["access_token"] == ann["access_token"] {
		t.Errorf("token after the update = the old one, want bob's")
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, nil); err != nil {
		t.Errorf("connection.test(bob): %v", err)
	}
}

var pastedCode = regexp.MustCompile(`<code id="code">([^<]+)</code>`)

func TestTestsignin_PastedCodeDenialAndCancel(t *testing.T) {
	b := StartBackend(t)
	draft := signInDraft(t.TempDir())

	// Without a browser on this computer: the service shows a code.
	st := b.startSignIn(t, map[string]any{"draft": draft, "mode": "code"})
	if strings.Contains(st.URL, "redirect_uri") {
		t.Errorf("signin.start(code) URL = %s, want no redirect", st.URL)
	}
	m := pastedCode.FindStringSubmatch(browse(t, st.URL))
	if m == nil {
		t.Fatalf("the page of the service shows no code")
	}
	var res signInResult
	if err := b.Call(Ctx(t), "signin.complete", map[string]any{"signInId": st.SignInID, "code": m[1]}, &res); err != nil ||
		res.Account != "ann <ann@example.com>" {
		t.Fatalf("signin.complete() = %+v, %v; want ann", res, err)
	}
	if again, err := b.waitSignIn(t, st.SignInID); err != nil || again != res {
		t.Errorf("signin.wait(after complete) = %+v, %v; want the same", again, err)
	}

	// Refused at the service.
	st = b.startSignIn(t, map[string]any{"draft": draft})
	browse(t, st.URL+"&deny=1")
	_, err := b.waitSignIn(t, st.SignInID)
	expectDetail(t, "signin.wait(denied)", err, rpc.KindAuth, "signInDenied")

	// Canceled: nothing to wait for any more.
	st = b.startSignIn(t, map[string]any{"draft": draft})
	if err := b.Call(Ctx(t), "signin.cancel", map[string]any{"signInId": st.SignInID}, nil); err != nil {
		t.Fatalf("signin.cancel: %v", err)
	}
	_, err = b.waitSignIn(t, st.SignInID)
	expectDetail(t, "signin.wait(canceled)", err, rpc.KindValidation, "signInStale")
	if _, err := http.Get(st.URL); err == nil {
		t.Errorf("the redirect after a cancel was answered, want nothing listening")
	}

	// Of another provider: stale, as after a restart.
	id, _ := b.signIn(t, map[string]any{"draft": draft}, "ann")
	other := map[string]any{"name": "p", "provider": "testpaths", "settings": map[string]any{"root": t.TempDir()},
		"signIn": id}
	var re *rpc.Error
	if err := b.Call(Ctx(t), "connection.create", other, nil); !errors.As(err, &re) || re.Kind() != rpc.KindInvalidParams {
		t.Errorf("connection.create(testpaths with a sign-in) = %v, want invalidParams", err)
	}
}

func (b *Backend) signInRefreshes(t *testing.T) int {
	t.Helper()
	var n struct {
		Count int `json:"count"`
	}
	if err := b.Call(Ctx(t), "debug.signInRefreshes", nil, &n); err != nil {
		t.Fatalf("debug.signInRefreshes: %v", err)
	}
	return n.Count
}

// createSignedIn creates a testsignin connection signed in as ann.
func (b *Backend) createSignedIn(t *testing.T, root string) string {
	t.Helper()
	draft := signInDraft(root)
	draft["signIn"], _ = b.signIn(t, map[string]any{"draft": draft}, "ann")
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", draft, &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	return c.ID
}

// Tokens that live for seconds: an expired one is refreshed once for many
// transfers at a time, the rotated refresh token is stored, and a revoked
// sign-in is signInExpired everywhere.
func TestTestsignin_RefreshAndRevoke(t *testing.T) {
	const lifetime = 3 * time.Second
	b := StartBackend(t, "OCTOD_DEBUG_TOKEN_TTL_MS=3000")
	root := t.TempDir()
	id := b.createSignedIn(t, root)
	before := b.storedToken(t, id)
	time.Sleep(lifetime + 100*time.Millisecond)

	files := make(map[string]string, 8)
	for i := range 8 {
		files[string(rune('a'+i))+".txt"] = strings.Repeat("x", i+1)
	}
	up := filepath.Join(t.TempDir(), "up")
	writeTree(t, up, files)
	res := b.ftpUpload(t, id, "", up, "")
	if len(res.Items) != 8 {
		t.Fatalf("transfer.upload() = %d transfers, want 8", len(res.Items))
	}
	if n := b.signInRefreshes(t); n != 1 {
		t.Errorf("refreshes for 8 transfers = %d, want 1", n)
	}
	after := b.storedToken(t, id)
	if after["access_token"] == before["access_token"] || after["refresh_token"] == before["refresh_token"] {
		t.Errorf("stored token after the refresh = the one before, want both tokens new (rotated)")
	}

	if err := b.Call(Ctx(t), "debug.revokeSignIns", nil, nil); err != nil {
		t.Fatalf("debug.revokeSignIns: %v", err)
	}
	expectDetail(t, "object.list(revoked)", b.Call(Ctx(t), "object.list",
		map[string]any{"connectionId": id, "prefix": ""}, nil), rpc.KindAuth, "signInExpired")
	expectDetail(t, "connection.test(revoked)", b.Call(Ctx(t), "connection.test",
		map[string]any{"id": id}, nil), rpc.KindAuth, "signInExpired")
	j := b.createJob(t, "down", "copy", ftpEP(id, "up"), local(t.TempDir()), nil)
	expectDetail(t, "job.dryRun(revoked)", b.Call(Ctx(t), "job.dryRun", map[string]any{"id": j.ID}, nil),
		rpc.KindAuth, "signInExpired")
}

// A refresh under way while the user signs in again loses: the keyring
// keeps the user's tokens.
func TestTestsignin_RefreshLosesToTheUser(t *testing.T) {
	const lifetime = 3 * time.Second
	b := StartBackend(t, "OCTOD_DEBUG_TOKEN_TTL_MS=3000", "OCTOD_DEBUG_TOKEN_DELAY_MS=1000")
	root := t.TempDir()
	id := b.createSignedIn(t, root)
	time.Sleep(lifetime + 100*time.Millisecond)

	listed := make(chan error, 1)
	go func() {
		listed <- b.Call(Ctx(t), "object.list", map[string]any{"connectionId": id, "prefix": ""}, nil)
	}()
	time.Sleep(200 * time.Millisecond)
	edit := signInDraft(root)
	edit["settings"].(map[string]any)["account"] = "ann <ann@example.com>"
	edit["settings"].(map[string]any)["accountId"] = "id-ann"
	signIn, _ := b.signIn(t, map[string]any{"id": id, "draft": edit}, "ann")
	edit["id"], edit["signIn"] = id, signIn
	if err := b.Call(Ctx(t), "connection.update", edit, nil); err != nil {
		t.Fatalf("connection.update: %v", err)
	}
	user := b.storedToken(t, id)
	if err := <-listed; err != nil {
		t.Fatalf("object.list during the refresh: %v", err)
	}
	if n := b.signInRefreshes(t); n != 1 {
		t.Errorf("refreshes = %d, want the one that lost", n)
	}
	if got := b.storedToken(t, id); got["access_token"] != user["access_token"] || got["refresh_token"] != user["refresh_token"] {
		t.Errorf("stored token after the lost refresh is not the user's")
	}
}
