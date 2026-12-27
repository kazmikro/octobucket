package conn

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

func ptr(s string) *string { return &s }

func newManager(t *testing.T) *Manager {
	t.Helper()
	m, err := Open(t.TempDir(), creds.NewMemory(), builtin.Registry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return m
}

// minioInput is a draft of a MinIO connection to endpoint.
func minioInput(name, endpoint string, secrets map[string]*string) Input {
	settings, _ := json.Marshal(map[string]any{
		"endpoint": endpoint, "accessKeyId": "AKID", "pathStyle": true,
	})
	return Input{Name: name, Provider: "minio", Settings: settings, Secrets: secrets}
}

func kindOf(err error) string {
	var e *rpc.Error
	if errors.As(err, &e) {
		return e.Kind() + ":" + e.Data.Field + "/" + e.Data.Detail
	}
	return ""
}

func TestNormalizeCodes(t *testing.T) {
	m := newManager(t)
	tests := []struct {
		name       string
		giveMutate func(*Input)
		wantKinds  []string
	}{
		{"valid", func(*Input) {}, nil},
		{"unknown provider", func(i *Input) { i.Provider = "x" },
			[]string{"validation:provider/" + ProblemUnknownProvider}},
		{"no name and no secret", func(i *Input) { i.Name = "  "; i.Secrets = nil },
			[]string{"validation:name/" + ProblemNameRequired,
				"validation:secretAccessKey/" + s3kind.ProblemSecretRequired}},
		{"unknown secret", func(i *Input) { i.Secrets["password"] = ptr("x") },
			[]string{"invalidParams:/"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := minioInput("n", "http://h:9000", map[string]*string{s3kind.SecretAccessKey: ptr("s")})
			tt.giveMutate(&in)
			err := m.Normalize(&in, source.SecretRequired)
			var got []string
			if problems, ok := FieldErrors(err); ok {
				for _, p := range problems {
					got = append(got, kindOf(p))
				}
			} else {
				got = []string{kindOf(err)}
			}
			if diff := cmp.Diff(tt.wantKinds, got); diff != "" {
				t.Errorf("Normalize() = %v, problems mismatch (-want +got):\n%s", err, diff)
			}
		})
	}
}

func TestCreateFailsWithTheFirstProblem(t *testing.T) {
	m := newManager(t)
	_, err := m.Create(t.Context(), minioInput(" ", "", nil))
	var re *rpc.Error
	if !errors.As(err, &re) {
		t.Fatalf("Create() = %v, want an *rpc.Error", err)
	}
	if re.Data.Field != "name" || errors.Unwrap(err) != nil {
		t.Fatalf("Create() = %v, want the name problem alone", err)
	}
}

func newLocalConnection(t *testing.T) (string, *creds.Memory, *Manager, Connection) {
	t.Helper()
	dir := t.TempDir()
	store := creds.NewMemory()
	m, err := Open(dir, store, builtin.Registry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	c, err := m.Create(t.Context(), minioInput("local", "http://127.0.0.1:19000", map[string]*string{
		s3kind.SecretAccessKey: ptr("top-secret-value"), s3kind.SessionToken: ptr("session-token-value"),
	}))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return dir, store, m, c
}

func TestManagerLifecycleKeepsSecretsOutOfFile(t *testing.T) {
	dir, store, m, c := newLocalConnection(t)
	if c.ID == "" || c.Kind != s3kind.KindID {
		t.Errorf("Create() = %+v, want an S3 connection with an ID", c)
	}
	wantSecrets := []string{s3kind.SecretAccessKey, s3kind.SessionToken}
	if diff := cmp.Diff(wantSecrets, c.Secrets); diff != "" {
		t.Errorf("Create() secrets mismatch (-want +got):\n%s", diff)
	}
	s, err := s3kind.DecodeSettings(c.Settings)
	if err != nil {
		t.Fatalf("DecodeSettings(%s): %v", c.Settings, err)
	}
	if s.Region != "us-east-1" || !s.PathStyle {
		t.Errorf("Create() settings = %s, want region us-east-1 and path style", c.Settings)
	}

	path := filepath.Join(dir, "connections.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(connections.json): %v", err)
	}
	if strings.Contains(string(data), "top-secret-value") ||
		strings.Contains(string(data), "session-token-value") {
		t.Errorf("connections.json = %s, want no secrets", data)
	}
	if !strings.Contains(string(data), `"version": 2`) {
		t.Errorf("connections.json = %s, want version 2", data)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(connections.json): %v", err)
	}
	if got := st.Mode().Perm(); got != 0o600 {
		t.Errorf("connections.json mode = %v, want %v", got, os.FileMode(0o600))
	}
	sec, err := m.Secrets(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("Secrets: %v", err)
	}
	if got := sec[s3kind.SecretAccessKey].Reveal(); got != "top-secret-value" {
		t.Errorf("Secrets()[%s] = %q, want %q", s3kind.SecretAccessKey, got, "top-secret-value")
	}
	if got := sec[s3kind.SessionToken].Reveal(); got != "session-token-value" {
		t.Errorf("Secrets()[%s] = %q, want %q", s3kind.SessionToken, got, "session-token-value")
	}
	// The keyring entries are named as the kind names the secrets.
	if v, ok := store.Dump()[c.ID+"/"+s3kind.SecretAccessKey]; !ok || v != "top-secret-value" {
		t.Errorf("keyring = %v, want %s/%s = top-secret-value",
			store.Dump(), c.ID, s3kind.SecretAccessKey)
	}
}

func TestManagerReloadsFromDisk(t *testing.T) {
	dir, store, _, c := newLocalConnection(t)
	m2, err := Open(dir, store, builtin.Registry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, err := m2.Get(c.ID)
	if err != nil {
		t.Fatalf("Get(%q) after reload: %v", c.ID, err)
	}
	if got.Name != "local" {
		t.Errorf("Get(%q).Name = %q, want %q", c.ID, got.Name, "local")
	}
	if m2.LegacyIgnored() {
		t.Error("LegacyIgnored() = true for a file of the current version, want false")
	}
}

// forgets is a runtime that records what the registry tells it to forget.
type forgets struct {
	source.Runtime

	ids []string
}

func (f *forgets) Forget(connID string) { f.ids = append(f.ids, connID) }

// recordForgets attaches a runtime to the kind of the connections of m that
// records Registry.Forget.
func recordForgets(t *testing.T, m *Manager) *forgets {
	t.Helper()
	f := &forgets{}
	if err := m.providers.SetRuntime(s3kind.KindID, f); err != nil {
		t.Fatalf("SetRuntime: %v", err)
	}
	return f
}

func TestManagerUpdateKeepsSecretClearsTokenRenames(t *testing.T) {
	_, store, m, c := newLocalConnection(t)
	changed := recordForgets(t, m)
	up, err := m.Update(t.Context(), c.ID, minioInput("renamed", "http://127.0.0.1:19000",
		map[string]*string{s3kind.SessionToken: ptr("")}))
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if up.Name != "renamed" {
		t.Errorf("Update().Name = %q, want %q", up.Name, "renamed")
	}
	if diff := cmp.Diff([]string{s3kind.SecretAccessKey}, up.Secrets); diff != "" {
		t.Errorf("Update() secrets mismatch (-want +got):\n%s", diff)
	}
	sec, err := m.Secrets(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("Secrets: %v", err)
	}
	if len(sec) != 1 || sec[s3kind.SecretAccessKey].Reveal() != "top-secret-value" {
		t.Errorf("Secrets() after update = %v, want only the stored secret key", sec)
	}
	_, err = store.Get(t.Context(), creds.ConnectionScope(c.ID), s3kind.SessionToken)
	if !errors.Is(err, creds.ErrNotFound) {
		t.Errorf("keyring session token: err = %v, want ErrNotFound", err)
	}
	if diff := cmp.Diff([]string{c.ID}, changed.ids); diff != "" {
		t.Errorf("Forget calls mismatch (-want +got):\n%s", diff)
	}
}

func TestManagerUpdateEmptySecretKeepsStoredNewReplaces(t *testing.T) {
	_, _, m, c := newLocalConnection(t)
	if _, err := m.Update(t.Context(), c.ID, minioInput("renamed", "http://127.0.0.1:19000",
		map[string]*string{s3kind.SecretAccessKey: ptr("")})); err != nil {
		t.Fatalf("Update with an empty secret: %v", err)
	}
	sec, _ := m.Secrets(t.Context(), c.ID)
	if got := sec[s3kind.SecretAccessKey].Reveal(); got != "top-secret-value" {
		t.Fatalf("secret after an empty one = %q, want the stored %q", got, "top-secret-value")
	}
	rotate := minioInput("renamed", "http://127.0.0.1:19000",
		map[string]*string{s3kind.SecretAccessKey: ptr("rotated")})
	if _, err := m.Update(t.Context(), c.ID, rotate); err != nil {
		t.Fatalf("Update with a new secret: %v", err)
	}
	sec, _ = m.Secrets(t.Context(), c.ID)
	if got := sec[s3kind.SecretAccessKey].Reveal(); got != "rotated" {
		t.Errorf("secret after rotation = %q, want %q", got, "rotated")
	}
}

func TestManagerDeleteRemovesKeyringEntries(t *testing.T) {
	_, store, m, c := newLocalConnection(t)
	changed := recordForgets(t, m)
	if err := m.Delete(t.Context(), c.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(store.Dump()) != 0 {
		t.Errorf("keyring after Delete = %v, want empty", store.Dump())
	}
	if diff := cmp.Diff([]string{c.ID}, changed.ids); diff != "" {
		t.Errorf("Forget calls mismatch (-want +got):\n%s", diff)
	}
	if _, err := m.Get(c.ID); kindOf(err) != "notFound:/" {
		t.Errorf("Get() after Delete = %v, want notFound", err)
	}
	if err := m.Delete(t.Context(), c.ID); kindOf(err) != "notFound:/" {
		t.Errorf("second Delete() = %v, want notFound", err)
	}
}

func TestSecretsMissingFromKeyring(t *testing.T) {
	store := creds.NewMemory()
	m, err := Open(t.TempDir(), store, builtin.Registry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	c, err := m.Create(t.Context(), minioInput("x", "http://10.0.0.1", map[string]*string{
		s3kind.SecretAccessKey: ptr("s"), s3kind.SessionToken: ptr("t"),
	}))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	_ = store.Remove(t.Context(), creds.ConnectionScope(c.ID), s3kind.SessionToken)
	if _, err := m.Secrets(t.Context(), c.ID); kindOf(err) != "auth:/" {
		t.Errorf("Secrets() = %v, want an auth error", err)
	}
	missing, err := m.MissingSecrets(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("MissingSecrets: %v", err)
	}
	if diff := cmp.Diff([]string{s3kind.SessionToken}, missing); diff != "" {
		t.Errorf("MissingSecrets() mismatch (-want +got):\n%s", diff)
	}
}

// Saved is the connection without the keyring: it answers while a secret
// is missing, where Target fails; both name the connection.
func TestSavedReadsNoKeyring(t *testing.T) {
	_, store, m, c := newLocalConnection(t)
	saved, err := m.Saved(c.ID)
	if err != nil {
		t.Fatalf("Saved: %v", err)
	}
	if saved.ConnID != c.ID || saved.Name != "local" || saved.Provider == nil ||
		saved.Provider.ID() != c.Provider || string(saved.Settings) != string(c.Settings) || saved.Secrets != nil {
		t.Errorf("Saved() = %+v, want the connection %s named local without secrets", saved, c.ID)
	}
	target, err := m.Target(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("Target: %v", err)
	}
	if target.Name != "local" || target.Secrets[s3kind.SecretAccessKey].Reveal() != "top-secret-value" {
		t.Errorf("Target() = %+v, want the connection named local with its secrets", target)
	}
	_ = store.Remove(t.Context(), creds.ConnectionScope(c.ID), s3kind.SessionToken)
	if _, err := m.Target(t.Context(), c.ID); kindOf(err) != "auth:/" {
		t.Errorf("Target() without a secret = %v, want an auth error", err)
	}
	if _, err := m.Saved(c.ID); err != nil {
		t.Errorf("Saved() without a secret = %v, want no error: it reads no keyring", err)
	}
	if _, err := m.Saved("nope"); kindOf(err) != "notFound:/" {
		t.Errorf("Saved(nope) = %v, want notFound", err)
	}
}

func TestStorageKeyAcrossConnections(t *testing.T) {
	m := newManager(t)
	secret := map[string]*string{s3kind.SecretAccessKey: ptr("s")}
	a, err := m.Create(t.Context(), minioInput("a", "http://127.0.0.1:19000", secret))
	if err != nil {
		t.Fatalf("Create(a): %v", err)
	}
	b, err := m.Create(t.Context(), minioInput("b", "HTTP://127.0.0.1:19000/", secret))
	if err != nil {
		t.Fatalf("Create(b): %v", err)
	}
	other, err := m.Create(t.Context(), minioInput("c", "http://127.0.0.1:19001", secret))
	if err != nil {
		t.Fatalf("Create(c): %v", err)
	}
	if m.StorageKey(a) != m.StorageKey(b) {
		t.Errorf("StorageKey(a) = %q, StorageKey(b) = %q, want equal: same endpoint",
			m.StorageKey(a), m.StorageKey(b))
	}
	if m.StorageKey(a) == m.StorageKey(other) {
		t.Errorf("StorageKey(a) = StorageKey(c) = %q, want different: other port", m.StorageKey(a))
	}
	if got := m.Summary(a); got != "127.0.0.1:19000" {
		t.Errorf("Summary(a) = %q, want %q", got, "127.0.0.1:19000")
	}
	gone := a
	gone.Provider = "gone"
	if m.StorageKey(gone) == m.StorageKey(a) {
		t.Errorf("StorageKey() of an unknown provider = %q, want different from a", m.StorageKey(gone))
	}
}

// A file of the first version is set aside, not converted, and reported
// until a connection is added.
func TestOpenSetsAsideAVersion1File(t *testing.T) {
	dir := t.TempDir()
	v1 := `{"version":1,"connections":[{"id":"old","name":"old","provider":"minio",` +
		`"endpoint":"http://h:9000","region":"us-east-1","accessKeyId":"AK","pathStyle":true,` +
		`"hasSessionToken":false}]}`
	if err := os.WriteFile(filepath.Join(dir, "connections.json"), []byte(v1), 0o600); err != nil {
		t.Fatalf("WriteFile(connections.json): %v", err)
	}
	// An earlier copy is kept.
	if err := os.WriteFile(filepath.Join(dir, "connections.v1.json"), []byte("earlier"), 0o600); err != nil {
		t.Fatalf("WriteFile(connections.v1.json): %v", err)
	}
	m, err := Open(dir, creds.NewMemory(), builtin.Registry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := m.List(); len(got) != 0 {
		t.Errorf("List() = %v, want empty", got)
	}
	if !m.LegacyIgnored() {
		t.Error("LegacyIgnored() = false, want true")
	}
	if _, err := os.Stat(filepath.Join(dir, "connections.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat(connections.json) = %v, want ErrNotExist", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "connections.v1.json.2")); string(got) != v1 {
		t.Errorf("connections.v1.json.2 = %q, want the v1 file", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "connections.v1.json")); string(got) != "earlier" {
		t.Errorf("connections.v1.json = %q, want the earlier copy", got)
	}
	// Opening again finds nothing to set aside and still reports it.
	m, err = Open(dir, creds.NewMemory(), builtin.Registry())
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	if !m.LegacyIgnored() {
		t.Fatal("LegacyIgnored() after reopening = false, want true")
	}
	if _, err := m.Create(t.Context(), minioInput("new", "http://10.0.0.1:9000",
		map[string]*string{s3kind.SecretAccessKey: ptr("s")})); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if m.LegacyIgnored() {
		t.Error("LegacyIgnored() after Create = true, want false")
	}
}

func TestOpenRefusesANewerVersion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "connections.json"),
		[]byte(`{"version":3,"connections":[]}`), 0o600); err != nil {
		t.Fatalf("WriteFile(connections.json): %v", err)
	}
	if _, err := Open(dir, creds.NewMemory(), builtin.Registry()); err == nil {
		t.Error("Open() of a version 3 file = nil error, want an error")
	}
}

func TestDraftSecrets(t *testing.T) {
	stored := map[string]creds.Secret{"a": creds.NewSecret("1"), "b": creds.NewSecret("2")}
	got := DraftSecrets(stored, map[string]*string{"a": ptr("new"), "b": ptr(""), "c": nil})
	if len(got) != 1 || got["a"].Reveal() != "new" {
		t.Errorf("DraftSecrets() = %v, want only a = new", got)
	}
	if stored["a"].Reveal() != "1" || len(stored) != 2 {
		t.Errorf("stored secrets after DraftSecrets() = %v, want unchanged", stored)
	}
}

func TestFailedSaveKeepsMemoryInSyncWithDisk(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir, creds.NewMemory(), builtin.Registry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	in := minioInput("a", "http://127.0.0.1:19000", map[string]*string{s3kind.SecretAccessKey: ptr("s")})
	c, err := m.Create(t.Context(), in)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if _, err := os.CreateTemp(dir, "probe"); err == nil {
		t.Skip("directory is still writable (running as root?)")
	}

	if _, err := m.Create(t.Context(), in); err == nil {
		t.Error("Create() to a read-only directory = nil error, want an error")
	}
	upd := in
	upd.Name = "renamed"
	if _, err := m.Update(t.Context(), c.ID, upd); err == nil {
		t.Error("Update() in a read-only directory = nil error, want an error")
	}
	if err := m.Delete(t.Context(), c.ID); err == nil {
		t.Error("Delete() in a read-only directory = nil error, want an error")
	}
	got := m.List()
	if len(got) != 1 || got[0].ID != c.ID || got[0].Name != "a" {
		t.Errorf("List() = %+v, want only the saved connection %q: memory diverged from disk", got, c.ID)
	}
}

func TestAvailable(t *testing.T) {
	m := newManager(t)
	s3c, err := m.Create(t.Context(), minioInput("s3", "http://127.0.0.1:9000",
		map[string]*string{s3kind.SecretAccessKey: ptr("s")}))
	if err != nil {
		t.Fatalf("Create(minio): %v", err)
	}
	ftp, err := m.Create(t.Context(), Input{Name: "ftp", Provider: "ftpserver",
		Settings: json.RawMessage(`{"host":"127.0.0.1","port":21,"user":"u","tls":"none"}`),
		Secrets:  map[string]*string{"password": ptr("p")}})
	if err != nil {
		t.Fatalf("Create(ftpserver): %v", err)
	}
	tests := []struct {
		name        string
		giveConn    string
		giveFeature source.FeatureID
		want        bool
	}{
		{"supported", s3c.ID, source.FeatureBuckets, true},
		{"partial", s3c.ID, source.FeatureLifecycle, true},
		{"unsupported", ftp.ID, source.FeatureBuckets, false},
		{"supported without buckets", ftp.ID, source.FeatureBrowse, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := m.Available(tt.giveConn, tt.giveFeature)
			if err != nil || got != tt.want {
				t.Errorf("Available(%s) = %v, %v; want %v", tt.giveFeature, got, err, tt.want)
			}
		})
	}
	if _, err := m.Available("missing", source.FeatureBuckets); kindOf(err) != "notFound:/" {
		t.Errorf("Available(missing) error = %v, want notFound", err)
	}
}

// Settings of an earlier shape of their kind are upgraded when the
// connections load, and the file is saved in the current shape.
func TestOpenUpgradesSettings(t *testing.T) {
	dir := t.TempDir()
	old := `{"version":2,"connections":[{"id":"a","name":"r2","provider":"r2","kind":"s3",` +
		`"settings":{"endpoint":"https://acc.eu.r2.cloudflarestorage.com","region":"auto",` +
		`"accessKeyId":"AK","accountId":"acc","jurisdiction":"eu","pathStyle":true},` +
		`"secrets":["secretAccessKey"]},` +
		`{"id":"b","name":"m","provider":"minio","kind":"s3",` +
		`"settings":{"endpoint":"http://h:9000","region":"us-east-1","accessKeyId":"AK","pathStyle":true},` +
		`"secrets":["secretAccessKey"]}]}`
	path := filepath.Join(dir, "connections.json")
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Open(dir, creds.NewMemory(), builtin.Registry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	want := map[string]string{
		"a": `{"endpoint":"https://acc.eu.r2.cloudflarestorage.com","region":"auto","accessKeyId":"AK",` +
			`"params":{"accountId":"acc","jurisdiction":"eu"},"pathStyle":true}`,
		"b": `{"endpoint":"http://h:9000","region":"us-east-1","accessKeyId":"AK","pathStyle":true}`,
	}
	for id, w := range want {
		c, err := m.Get(id)
		if err != nil {
			t.Fatalf("Get(%s): %v", id, err)
		}
		if string(c.Settings) != w {
			t.Errorf("Get(%s).Settings = %s, want %s", id, c.Settings, w)
		}
	}
	if got := m.Summary(mustGet(t, m, "a")); got != "acc.eu.r2.cloudflarestorage.com" {
		t.Errorf("Summary(a) = %q, want the host of the saved endpoint", got)
	}
	again, err := Open(dir, creds.NewMemory(), builtin.Registry())
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, mustGet(t, again, "a").Settings); err != nil {
		t.Fatal(err)
	}
	if c := mustGet(t, again, "a"); compact.String() != want["a"] {
		t.Errorf("Get(a) after reopening = %s, want the upgraded settings saved: %s", c.Settings, want["a"])
	}
}

func mustGet(t *testing.T, m *Manager, id string) Connection {
	t.Helper()
	c, err := m.Get(id)
	if err != nil {
		t.Fatalf("Get(%s): %v", id, err)
	}
	return c
}
