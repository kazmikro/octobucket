package conn

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

func secretsOf(t *testing.T, m *Manager, id string) map[string]string {
	t.Helper()
	sec, err := m.Secrets(t.Context(), id)
	if err != nil {
		t.Fatalf("Secrets(%s): %v", id, err)
	}
	out := make(map[string]string, len(sec))
	for name, v := range sec {
		out[name] = v.Reveal()
	}
	return out
}

func secretMap(kv ...string) map[string]creds.Secret {
	out := make(map[string]creds.Secret, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = creds.NewSecret(kv[i+1])
	}
	return out
}

func TestReplaceSecretsComparesAndSwaps(t *testing.T) {
	_, _, m, c := newLocalConnection(t)
	forgets := recordForgets(t, m)

	err := m.ReplaceSecrets(t.Context(), c.ID,
		secretMap(s3kind.SessionToken, "session-token-value"), secretMap(s3kind.SessionToken, "renewed-token"))
	if err != nil {
		t.Fatalf("ReplaceSecrets(prev = stored): %v", err)
	}
	want := map[string]string{s3kind.SecretAccessKey: "top-secret-value", s3kind.SessionToken: "renewed-token"}
	if diff := cmp.Diff(want, secretsOf(t, m, c.ID)); diff != "" {
		t.Errorf("secrets after a replace mismatch (-want +got):\n%s", diff)
	}

	err = m.ReplaceSecrets(t.Context(), c.ID,
		secretMap(s3kind.SessionToken, "session-token-value"), secretMap(s3kind.SessionToken, "lost-the-race"))
	if !errors.Is(err, source.ErrSecretsChanged) {
		t.Errorf("ReplaceSecrets(prev = an earlier value) = %v, want ErrSecretsChanged", err)
	}
	if diff := cmp.Diff(want, secretsOf(t, m, c.ID)); diff != "" {
		t.Errorf("secrets after a lost replace mismatch (-want +got):\n%s", diff)
	}
	if len(forgets.ids) != 0 {
		t.Errorf("Forget calls = %v, want none: the runtime that writes updates itself", forgets.ids)
	}
}

func TestReplaceSecretsAddsAName(t *testing.T) {
	m := newManager(t)
	c, err := m.Create(t.Context(), minioInput("n", "http://127.0.0.1:19000",
		map[string]*string{s3kind.SecretAccessKey: ptr("top-secret-value")}))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := m.ReplaceSecrets(t.Context(), c.ID, nil, secretMap(s3kind.SessionToken, "new-token")); err != nil {
		t.Fatalf("ReplaceSecrets(a new name): %v", err)
	}
	if diff := cmp.Diff([]string{s3kind.SecretAccessKey, s3kind.SessionToken}, mustGet(t, m, c.ID).Secrets); diff != "" {
		t.Errorf("names after a replace mismatch (-want +got):\n%s", diff)
	}
	reopened, err := Open(filepath.Dir(m.path), m.secrets, m.providers)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := mustGet(t, reopened, c.ID).Secrets; !cmp.Equal(got, []string{s3kind.SecretAccessKey, s3kind.SessionToken}) {
		t.Errorf("names after reopening = %v, want the added one saved", got)
	}
	err = m.ReplaceSecrets(t.Context(), c.ID, nil, secretMap(s3kind.SessionToken, "again"))
	if !errors.Is(err, source.ErrSecretsChanged) {
		t.Errorf("ReplaceSecrets(prev empty, but stored) = %v, want ErrSecretsChanged", err)
	}
}

func TestReplaceSecretsRefuses(t *testing.T) {
	_, _, m, c := newLocalConnection(t)
	tests := []struct {
		name     string
		giveID   string
		givePrev map[string]creds.Secret
		giveNext map[string]creds.Secret
		wantKind string
	}{
		{name: "unknown name", giveID: c.ID, giveNext: secretMap("password", "x-x-x-x-x")},
		{name: "empty value", giveID: c.ID, givePrev: secretMap(s3kind.SessionToken, "session-token-value"),
			giveNext: secretMap(s3kind.SessionToken, "")},
		{name: "no connection", giveID: "gone", giveNext: secretMap(s3kind.SessionToken, "x-x-x-x-x"),
			wantKind: "notFound:/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.ReplaceSecrets(t.Context(), tt.giveID, tt.givePrev, tt.giveNext)
			if err == nil || errors.Is(err, source.ErrSecretsChanged) || kindOf(err) != tt.wantKind {
				t.Errorf("ReplaceSecrets() = %v, want a refusal %q", err, tt.wantKind)
			}
		})
	}
	if got := secretsOf(t, m, c.ID)[s3kind.SessionToken]; got != "session-token-value" {
		t.Errorf("session token after refusals = %q, want it unchanged", got)
	}
}

// A refresh racing the user: whatever order the locks give, the user's
// secret is what stays, and nothing comes back after a delete.
func TestReplaceSecretsRacesUpdateAndDelete(t *testing.T) {
	_, store, m, c := newLocalConnection(t)
	var wg sync.WaitGroup
	results := make(chan error, 20)
	for i := range 20 {
		wg.Go(func() {
			results <- m.ReplaceSecrets(t.Context(), c.ID,
				secretMap(s3kind.SessionToken, "session-token-value"),
				secretMap(s3kind.SessionToken, fmt.Sprintf("refreshed-%02d", i)))
		})
	}
	wg.Go(func() {
		_, err := m.Update(t.Context(), c.ID, minioInput("local", "http://127.0.0.1:19000",
			map[string]*string{s3kind.SessionToken: ptr("signed-in-again")}))
		if err != nil {
			t.Errorf("Update: %v", err)
		}
	})
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, source.ErrSecretsChanged):
			t.Errorf("ReplaceSecrets() = %v, want nil or ErrSecretsChanged", err)
		}
	}
	if wins > 1 {
		t.Errorf("%d replaces of the same value won, want at most one", wins)
	}
	got := secretsOf(t, m, c.ID)[s3kind.SessionToken]
	if got != "signed-in-again" {
		t.Errorf("session token = %q, want the user's", got)
	}

	done := make(chan error, 1)
	wg.Go(func() {
		done <- m.ReplaceSecrets(t.Context(), c.ID, secretMap(s3kind.SessionToken, got),
			secretMap(s3kind.SessionToken, "after-delete"))
	})
	if err := m.Delete(t.Context(), c.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	wg.Wait()
	if err := <-done; err != nil && kindOf(err) != "notFound:/" {
		t.Errorf("ReplaceSecrets() racing Delete = %v, want nil or notFound", err)
	}
	if len(store.Dump()) != 0 {
		t.Errorf("keyring after Delete = %v, want empty", store.Dump())
	}
}
