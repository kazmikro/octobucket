package conn

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const testPEM = "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"

func newDebugManager(t *testing.T) (*Manager, *creds.Memory) {
	t.Helper()
	store := creds.NewMemory()
	m, err := Open(t.TempDir(), store, builtin.DebugRegistry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return m, store
}

// pathsInput is a draft of a testpaths connection, whose secret "key" may
// be taken from a file.
func pathsInput(t *testing.T, secrets map[string]*string, files map[string]string) Input {
	t.Helper()
	settings, err := json.Marshal(testdir.Settings{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return Input{Name: "p", Provider: testdir.PathsID, Settings: settings, Secrets: secrets, Files: files}
}

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// problemOf is "kind:field/detail" and the params of an error.
func problemOf(err error) (string, map[string]any) {
	if err == nil {
		return "", nil
	}
	re := rpc.AsError(err)
	if re.Data == nil {
		return "", nil
	}
	return re.Kind() + ":" + re.Data.Field + "/" + re.Data.Detail, re.Data.Params
}

func TestNormalizeTakesSecretsFromFiles(t *testing.T) {
	key := writeTemp(t, "id_test", testPEM)
	notPEM := writeTemp(t, "notes.txt", "not a key")
	empty := writeTemp(t, "empty", "")
	large := writeTemp(t, "large", strings.Repeat("x", MaxSecretFile+1))
	missing := filepath.Join(t.TempDir(), "none")
	folder := t.TempDir()
	tests := []struct {
		name       string
		giveFiles  map[string]string
		giveSecret map[string]*string
		wantKey    string
		wantErr    string
		wantParams map[string]any
	}{
		{name: "read", giveFiles: map[string]string{"key": key}, wantKey: testPEM},
		{name: "checked by the kind", giveFiles: map[string]string{"key": notPEM},
			wantErr: "validation:key/" + testdir.ProblemKeyNotPEM},
		{name: "missing", giveFiles: map[string]string{"key": missing},
			wantErr: "validation:key/" + ProblemFileNotReadable, wantParams: map[string]any{"path": missing}},
		{name: "a folder", giveFiles: map[string]string{"key": folder},
			wantErr: "validation:key/" + ProblemFileNotReadable, wantParams: map[string]any{"path": folder}},
		{name: "too large", giveFiles: map[string]string{"key": large},
			wantErr:    "validation:key/" + ProblemFileTooLarge,
			wantParams: map[string]any{"path": large, "max": MaxSecretFile}},
		{name: "empty", giveFiles: map[string]string{"key": empty},
			wantErr: "validation:key/" + ProblemFileEmpty, wantParams: map[string]any{"path": empty}},
		{name: "relative path", giveFiles: map[string]string{"key": "id_test"},
			wantErr: "invalidParams:/"},
		{name: "a secret without fromFile", giveFiles: map[string]string{"token": key},
			wantErr: "invalidParams:/"},
		{name: "not a secret of the kind", giveFiles: map[string]string{"root": key},
			wantErr: "invalidParams:/"},
		{name: "sent and taken from a file", giveFiles: map[string]string{"key": key},
			giveSecret: map[string]*string{"key": ptr(testPEM)}, wantErr: "invalidParams:/"},
		{name: "removed and taken from a file", giveFiles: map[string]string{"key": key},
			giveSecret: map[string]*string{"key": ptr("")}, wantErr: "invalidParams:/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := newDebugManager(t)
			in := pathsInput(t, tt.giveSecret, tt.giveFiles)
			err := m.Normalize(&in, source.SecretRequired)
			got, params := problemOf(err)
			if got != tt.wantErr || !cmp.Equal(params, tt.wantParams) {
				t.Fatalf("Normalize() = %v %v, want %q %v", err, params, tt.wantErr, tt.wantParams)
			}
			if err != nil {
				return
			}
			if in.Files != nil || in.Secrets["key"] == nil || *in.Secrets["key"] != tt.wantKey {
				t.Errorf("Normalize() draft files %v, key %v; want no files and the key read", in.Files, in.Secrets["key"])
			}
		})
	}
}

// Resolve checks a file without reading it, and the kind does not check
// the value it has not got.
func TestResolveChecksFilesWithoutReading(t *testing.T) {
	m, _ := newDebugManager(t)
	notPEM := writeTemp(t, "notes.txt", "not a key")
	in := pathsInput(t, nil, map[string]string{"key": notPEM})
	if err := m.Resolve(&in, source.SecretRequired); err != nil {
		t.Fatalf("Resolve() = %v, want no problem", err)
	}
	if v := in.Secrets["key"]; v == nil || *v == "not a key" {
		t.Errorf("Resolve() key = %v, want a placeholder, not the content", v)
	}
	missing := pathsInput(t, nil, map[string]string{"key": filepath.Join(t.TempDir(), "none")})
	if got, _ := problemOf(m.Resolve(&missing, source.SecretRequired)); got != "validation:key/"+ProblemFileNotReadable {
		t.Errorf("Resolve(missing file) = %s, want %s", got, ProblemFileNotReadable)
	}
}

// A secret from a file follows the rules of a sent one on update: kept when
// neither is sent, replaced by a file, removed with "".
func TestUpdateWithSecretsFromFiles(t *testing.T) {
	m, store := newDebugManager(t)
	first := writeTemp(t, "first", testPEM)
	second := writeTemp(t, "second", strings.Replace(testPEM, "AAAA", "BBBB", 1))
	in := pathsInput(t, nil, map[string]string{"key": first})
	c, err := m.Create(t.Context(), in)
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	stored := func() (string, []string) {
		t.Helper()
		got, err := m.Get(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		return store.Dump()[c.ID+"/key"], got.Secrets
	}
	if key, names := stored(); key != testPEM || !cmp.Equal(names, []string{"key"}) {
		t.Fatalf("after Create() key = %q, secrets %v; want the file and [key]", key, names)
	}
	steps := []struct {
		name       string
		giveSecret map[string]*string
		giveFiles  map[string]string
		wantErr    bool
		wantKey    string
	}{
		{name: "neither sent: kept", wantKey: testPEM},
		{name: "another file: replaced", giveFiles: map[string]string{"key": second},
			wantKey: strings.Replace(testPEM, "AAAA", "BBBB", 1)},
		{name: "both: refused, kept", giveFiles: map[string]string{"key": first},
			giveSecret: map[string]*string{"key": ptr(testPEM)}, wantErr: true,
			wantKey: strings.Replace(testPEM, "AAAA", "BBBB", 1)},
		{name: "empty: removed", giveSecret: map[string]*string{"key": ptr("")}},
	}
	for _, st := range steps {
		next := in
		next.Secrets, next.Files = st.giveSecret, st.giveFiles
		_, err := m.Update(t.Context(), c.ID, next)
		if (err != nil) != st.wantErr {
			t.Fatalf("%s: Update() = %v, want error %v", st.name, err, st.wantErr)
		}
		if key, _ := stored(); key != st.wantKey {
			t.Errorf("%s: stored key = %q, want %q", st.name, key, st.wantKey)
		}
	}
}

// The testdir provider has no key: neither sent nor from a file.
func TestTestdirTakesNoKey(t *testing.T) {
	m, _ := newDebugManager(t)
	key := writeTemp(t, "id_test", testPEM)
	for _, in := range []Input{
		{Name: "d", Provider: testdir.ID, Settings: json.RawMessage(`{"root":"/tmp"}`),
			Secrets: map[string]*string{"key": ptr(testPEM)}},
		{Name: "d", Provider: testdir.ID, Settings: json.RawMessage(`{"root":"/tmp"}`),
			Files: map[string]string{"key": key}},
	} {
		if got, _ := problemOf(m.Normalize(&in, source.SecretRequired)); got != "invalidParams:/" {
			t.Errorf("Normalize(testdir with a key) = %s, want invalidParams", got)
		}
	}
}
