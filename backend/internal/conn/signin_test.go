package conn

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/source"
)

type fakeGrants struct {
	grants   map[string]source.Grant
	provider string
	consumed []string
}

func (f *fakeGrants) Grant(id, provider string) (source.Grant, bool) {
	g, ok := f.grants[id]
	return g, ok && provider == f.provider
}

func (f *fakeGrants) Consume(id string) { f.consumed = append(f.consumed, id) }

const signedToken = `{"access_token":"access-0001","refresh_token":"refresh-0001"}`

func newSignInManager(t *testing.T) (*Manager, *creds.Memory, *fakeGrants) {
	t.Helper()
	g := &fakeGrants{provider: testdir.SignInID, grants: map[string]source.Grant{"si_1": {
		Secrets:  map[string]creds.Secret{testdir.SecretToken: creds.NewSecret(signedToken)},
		Settings: map[string]any{"account": "Ann", "accountId": "id-ann"},
		Account:  "Ann",
	}}}
	store := creds.NewMemory()
	m, err := Open(t.TempDir(), store, builtin.DebugRegistry(), WithGrants(g))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return m, store, g
}

func signInInput(t *testing.T, signIn string) Input {
	t.Helper()
	settings, err := json.Marshal(testdir.Settings{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return Input{Name: "s", Provider: testdir.SignInID, Settings: settings, SignIn: signIn}
}

func TestNormalizeTakesTheSignIn(t *testing.T) {
	m, _, _ := newSignInManager(t)
	tests := []struct {
		name         string
		giveSignIn   string
		giveProvider string
		giveResolve  bool
		wantProblem  string
		wantToken    string
		wantAccount  string
	}{
		{name: "grant", giveSignIn: "si_1", wantToken: signedToken, wantAccount: "Ann"},
		{name: "resolve sees a placeholder", giveSignIn: "si_1", giveResolve: true, wantToken: "*", wantAccount: "Ann"},
		{name: "none", wantProblem: "validation:account/" + source.ProblemSignInRequired},
		{name: "unknown", giveSignIn: "si_2", wantProblem: "validation:account/" + source.ProblemSignInStale},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := signInInput(t, tt.giveSignIn)
			normalize := m.Normalize
			if tt.giveResolve {
				normalize = m.Resolve
			}
			err := normalize(&in, source.SecretRequired)
			got, _ := problemOf(err)
			if got != tt.wantProblem {
				t.Fatalf("Normalize() = %v, want problem %q", err, tt.wantProblem)
			}
			if tt.wantProblem != "" {
				return
			}
			if v := in.Secrets[testdir.SecretToken]; v == nil || *v != tt.wantToken {
				t.Errorf("token = %v, want %q", v, tt.wantToken)
			}
			s, _ := testdirSettings(in.Settings)
			if s.Account != tt.wantAccount || s.AccountID != "id-ann" {
				t.Errorf("settings = %s, want the account of the grant", in.Settings)
			}
		})
	}
}

func testdirSettings(raw json.RawMessage) (testdir.Settings, error) {
	var s testdir.Settings
	err := json.Unmarshal(raw, &s)
	return s, err
}

func TestSignInOfAnotherProviderIsStale(t *testing.T) {
	m, _, g := newSignInManager(t)
	g.provider = testdir.PathsID
	in := signInInput(t, "si_1")
	if got, _ := problemOf(m.Normalize(&in, source.SecretRequired)); got != "validation:account/"+source.ProblemSignInStale {
		t.Errorf("Normalize(grant of another provider) = %q, want signInStale", got)
	}
	paths := pathsInput(t, nil, nil)
	paths.SignIn = "si_1"
	if got, _ := problemOf(m.Normalize(&paths, source.SecretRequired)); got != "invalidParams:/" {
		t.Errorf("Normalize(sign-in for a provider without one) = %q, want invalidParams", got)
	}
}

func TestCreateConsumesTheSignIn(t *testing.T) {
	m, store, g := newSignInManager(t)
	c, err := m.Create(t.Context(), signInInput(t, "si_1"))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if diff := cmp.Diff([]string{"si_1"}, g.consumed); diff != "" {
		t.Errorf("consumed mismatch (-want +got):\n%s", diff)
	}
	if got := store.Dump()[c.ID+"/"+testdir.SecretToken]; got != signedToken {
		t.Errorf("keyring token = %q, want the grant's", got)
	}
	// Without a new sign-in an update keeps the token.
	in := signInInput(t, "")
	in.Settings, _ = source.WithTopSettings(in.Settings, map[string]any{"account": "Ann", "accountId": "id-ann"})
	if _, err := m.Update(t.Context(), c.ID, in); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := store.Dump()[c.ID+"/"+testdir.SecretToken]; got != signedToken || len(g.consumed) != 1 {
		t.Errorf("keyring token after an update = %q, consumed %v; want it kept", got, g.consumed)
	}
}
