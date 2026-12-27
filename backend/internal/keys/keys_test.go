package keys

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

func material(seed byte) []byte { return bytes.Repeat([]byte{seed}, 32) }

func b64(seed byte) creds.Secret {
	return creds.NewSecret(base64.StdEncoding.EncodeToString(material(seed)))
}

func newVault(t *testing.T) (*Vault, *creds.Memory, string) {
	t.Helper()
	dir, store := t.TempDir(), creds.NewMemory()
	v, err := Open(dir, store)
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	return v, store, dir
}

func kind(err error) string {
	if err == nil {
		return ""
	}
	return rpc.AsError(err).Kind()
}

func TestImportAcceptsBase64AndHex(t *testing.T) {
	raw := material(7)
	tests := []struct {
		name     string
		give     string
		wantKind string
	}{
		{name: "base64", give: base64.StdEncoding.EncodeToString(raw)},
		{name: "base64 without padding", give: base64.RawStdEncoding.EncodeToString(raw)},
		{name: "URL-safe base64", give: base64.URLEncoding.EncodeToString(raw)},
		{name: "hex", give: hex.EncodeToString(raw)},
		{name: "surrounding space", give: "  " + hex.EncodeToString(raw) + "\n"},
		{
			name: "wrapped over two lines",
			give: hex.EncodeToString(raw)[:40] + "\n  " + hex.EncodeToString(raw)[40:],
		},
		{name: "128 bits", give: hex.EncodeToString(raw[:16]), wantKind: rpc.KindValidation},
		{name: "not a key", give: "correct horse battery staple", wantKind: rpc.KindValidation},
		{name: "empty", give: "", wantKind: rpc.KindValidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, _, _ := newVault(t)
			k, err := v.Import(t.Context(), "backup", creds.NewSecret(tt.give))
			if kind(err) != tt.wantKind {
				t.Fatalf("Import(%q) kind = %q, want %q (%v)", tt.give, kind(err), tt.wantKind, err)
			}
			if err != nil {
				return
			}
			got, err := v.Material(t.Context(), k.ID)
			if err != nil {
				t.Fatalf("Material(): %v", err)
			}
			if want, _ := source.NewCustomerKey(raw); got != want {
				t.Error("Material() differs from the imported key")
			}
			if len(k.Fingerprint) != 16 {
				t.Errorf("Import().Fingerprint = %q, want 16 characters", k.Fingerprint)
			}
		})
	}
}

func TestKeyMaterialStaysOutOfTheFile(t *testing.T) {
	v, store, dir := newVault(t)
	k, err := v.Import(t.Context(), "backup", b64(7))
	if err != nil {
		t.Fatalf("Import(): %v", err)
	}
	data, err := os.ReadFile(dir + "/keys.json")
	if err != nil {
		t.Fatalf("os.ReadFile(keys.json): %v", err)
	}
	for _, form := range []string{b64(7).Reveal(), hex.EncodeToString(material(7))} {
		if strings.Contains(string(data), form) {
			t.Error("keys.json contains the key material, want it only in the keyring")
		}
	}
	if !strings.Contains(string(data), k.ID) {
		t.Errorf("keys.json lacks the key id %s", k.ID)
	}

	reopened, err := Open(dir, store)
	if err != nil {
		t.Fatalf("Open() again: %v", err)
	}
	a, err := v.Material(t.Context(), k.ID)
	if err != nil {
		t.Fatalf("Material(): %v", err)
	}
	b, err := reopened.Material(t.Context(), k.ID)
	if err != nil {
		t.Fatalf("Material() after reopening: %v", err)
	}
	if a != b {
		t.Error("Material() after reopening differs, want the same key")
	}
}

func TestImportRefusesDuplicates(t *testing.T) {
	v, _, _ := newVault(t)
	if _, err := v.Import(t.Context(), "backup", b64(1)); err != nil {
		t.Fatalf("Import(): %v", err)
	}
	_, err := v.Import(t.Context(), "other name", b64(1))
	if kind(err) != rpc.KindConflict {
		t.Errorf("Import(same material) = %v, want kind %s", err, rpc.KindConflict)
	}
	_, err = v.Import(t.Context(), "backup", b64(2))
	if kind(err) != rpc.KindValidation {
		t.Errorf("Import(same name) = %v, want kind %s", err, rpc.KindValidation)
	}
	if n := len(v.List()); n != 1 {
		t.Errorf("len(List()) = %d, want 1", n)
	}
}

func TestBucketDefaultReplacesConnectionDefault(t *testing.T) {
	v, _, _ := newVault(t)
	a, _ := v.Import(t.Context(), "a", b64(1))
	b, _ := v.Import(t.Context(), "b", b64(2))
	set := func(d Default) {
		t.Helper()
		if err := v.SetDefault(d); err != nil {
			t.Fatalf("SetDefault(%+v): %v", d, err)
		}
	}
	set(Default{ConnID: "c1", KeyID: a.ID})
	set(Default{ConnID: "c1", Bucket: "own", KeyID: b.ID})
	set(Default{ConnID: "c1", Bucket: "plain"}) // explicitly no key

	tests := []struct {
		name       string
		giveConn   string
		giveBucket string
		wantKey    string
	}{
		{name: "follows the connection", giveConn: "c1", giveBucket: "any", wantKey: a.ID},
		{name: "own key", giveConn: "c1", giveBucket: "own", wantKey: b.ID},
		{name: "explicitly none", giveConn: "c1", giveBucket: "plain"},
		{name: "another connection", giveConn: "c2", giveBucket: "own"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := v.DefaultFor(tt.giveConn, tt.giveBucket).KeyID; got != tt.wantKey {
				t.Errorf("DefaultFor(%s, %s).KeyID = %q, want %q",
					tt.giveConn, tt.giveBucket, got, tt.wantKey)
			}
		})
	}

	if err := v.ClearDefault("c1", "plain"); err != nil {
		t.Fatalf("ClearDefault(): %v", err)
	}
	if d := v.DefaultFor("c1", "plain"); d.KeyID != a.ID {
		t.Errorf("DefaultFor(c1, plain) after ClearDefault = %+v, want the connection's key %s",
			d, a.ID)
	}
	if err := v.SetDefault(Default{ConnID: "c1", KeyID: "nope"}); kind(err) != rpc.KindNotFound {
		t.Errorf("SetDefault(unknown key id) = %v, want kind %s", err, rpc.KindNotFound)
	}
}

func TestOpenMigratesVersion1Defaults(t *testing.T) {
	dir := t.TempDir()
	const v1 = `{"version": 1, "keys": [], "defaults": [
		{"connectionId": "c", "bucket": "same", "readKeyId": "a", "writeKeyId": "a"},
		{"connectionId": "c", "bucket": "read", "readKeyId": "a"},
		{"connectionId": "c", "bucket": "write", "writeKeyId": "b"},
		{"connectionId": "c", "bucket": "both", "readKeyId": "a", "writeKeyId": "b"},
		{"connectionId": "c", "bucket": "none"}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "keys.json"), []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := Open(dir, creds.NewMemory())
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	tests := []struct {
		giveBucket string
		wantKey    string
	}{
		{"same", "a"},
		{"read", "a"},
		{"write", "b"},
		{"both", "a"},
		{"none", ""},
	}
	for _, tt := range tests {
		t.Run(tt.giveBucket, func(t *testing.T) {
			if got := v.DefaultFor("c", tt.giveBucket).KeyID; got != tt.wantKey {
				t.Errorf("DefaultFor(c, %s).KeyID = %q, want %q", tt.giveBucket, got, tt.wantKey)
			}
		})
	}
}

func TestOpenRefusesANewerVersion(t *testing.T) {
	dir := t.TempDir()
	newer := []byte(`{"version": 99, "keys": [], "defaults": []}`)
	if err := os.WriteFile(filepath.Join(dir, "keys.json"), newer, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, creds.NewMemory()); err == nil {
		t.Error("Open(version 99) = nil error, want an error")
	}
}

func TestDeleteRefusesAKeyInUse(t *testing.T) {
	v, store, _ := newVault(t)
	k, _ := v.Import(t.Context(), "a", b64(1))
	if err := v.SetDefault(Default{ConnID: "c1", Bucket: "b", KeyID: k.ID}); err != nil {
		t.Fatalf("SetDefault(): %v", err)
	}
	if err := v.Delete(t.Context(), k.ID, nil); kind(err) != rpc.KindConflict {
		t.Fatalf("Delete(default key) = %v, want kind %s", err, rpc.KindConflict)
	}
	if err := v.ForgetConnection("c1"); err != nil {
		t.Fatalf("ForgetConnection(): %v", err)
	}
	if err := v.Delete(t.Context(), k.ID, nil); err != nil {
		t.Fatalf("Delete(): %v", err)
	}
	if n := len(store.Dump()); n != 0 {
		t.Errorf("keyring holds %d entries after Delete(), want 0", n)
	}
	if _, err := v.Material(t.Context(), k.ID); kind(err) != rpc.KindNotFound {
		t.Errorf("Material(deleted key) = %v, want kind %s", err, rpc.KindNotFound)
	}
}

func TestMaterialMissingFromKeyring(t *testing.T) {
	v, store, _ := newVault(t)
	k, _ := v.Import(t.Context(), "a", b64(1))
	_ = store.Remove(t.Context(), creds.KeyScope(k.ID), materialName)
	if _, err := v.Material(t.Context(), k.ID); kind(err) != rpc.KindKeyRequired {
		t.Errorf("Material(key gone from the keyring) = %v, want kind %s", err, rpc.KindKeyRequired)
	}
}

func TestCheckJudgesAsImportDoes(t *testing.T) {
	raw := material(7)
	whole := hex.EncodeToString(raw)
	saved := b64(9)
	name := func(s string) *string { return &s }
	tests := []struct {
		name            string
		giveName        *string
		giveKey         string
		wantFormat      string
		wantBits        int
		wantFingerprint bool
		wantProblems    []Problem
	}{
		{
			name: "hex", giveName: name("new"), giveKey: whole,
			wantFormat: "hex", wantBits: 256, wantFingerprint: true,
		},
		{
			name: "URL-safe base64 without a name", giveKey: base64.RawURLEncoding.EncodeToString(raw),
			wantFormat: "base64", wantBits: 256, wantFingerprint: true,
		},
		{
			name: "wrapped", giveName: name("new"), giveKey: whole[:30] + "\n  " + whole[30:],
			wantFormat: "hex", wantBits: 256, wantFingerprint: true,
		},
		{
			name: "192 bits of hex", giveName: name("new"), giveKey: strings.Repeat("11", 24),
			wantFormat: "hex", wantBits: 192,
			wantProblems: []Problem{{Field: "key", Reason: ProblemMaterialLength, Params: map[string]any{
				"format": "hex", "bits": 192, "wantBits": 256,
			}}},
		},
		{
			name: "neither encoding", giveName: name("new"), giveKey: "correct horse battery staple",
			wantProblems: []Problem{{Field: "key", Reason: ProblemMaterialEncoding}},
		},
		{
			name: "nothing yet", giveName: name(" "), giveKey: " ",
			wantProblems: []Problem{
				{Field: "name", Reason: ProblemNameRequired},
				{Field: "key", Reason: ProblemMaterialRequired},
			},
		},
		{
			name: "a saved key under a taken name", giveName: name(" saved "), giveKey: saved.Reveal(),
			wantFormat: "base64", wantBits: 256, wantFingerprint: true,
			wantProblems: []Problem{
				{Field: "name", Reason: ProblemNameTaken, Params: map[string]any{"name": "saved"}},
				{Field: "key", Reason: ProblemDuplicate, Params: map[string]any{
					"name": "saved", "fingerprint": fingerprintOf(material(9)),
				}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, store, dir := newVault(t)
			if _, err := v.Import(t.Context(), "saved", saved); err != nil {
				t.Fatalf("Import(saved): %v", err)
			}
			before, _ := os.ReadFile(filepath.Join(dir, "keys.json"))
			entries := len(store.Dump())

			got := v.Check(t.Context(), tt.giveName, creds.NewSecret(tt.giveKey))

			if got.Format != tt.wantFormat || got.Bits != tt.wantBits {
				t.Errorf("Check() format, bits = %q, %d, want %q, %d",
					got.Format, got.Bits, tt.wantFormat, tt.wantBits)
			}
			if (got.Fingerprint != "") != tt.wantFingerprint {
				t.Errorf("Check().Fingerprint = %q, want one: %v", got.Fingerprint, tt.wantFingerprint)
			}
			want := tt.wantProblems
			if want == nil {
				want = []Problem{}
			}
			if diff := cmp.Diff(want, got.Problems); diff != "" {
				t.Errorf("Check().Problems mismatch (-want +got):\n%s", diff)
			}
			after, _ := os.ReadFile(filepath.Join(dir, "keys.json"))
			if !bytes.Equal(before, after) || len(store.Dump()) != entries {
				t.Error("Check() changed keys.json or the keyring, want nothing saved")
			}

			// Import refuses with the first problem Check found, or takes it.
			importName := "unnamed"
			if tt.giveName != nil {
				importName = *tt.giveName
			}
			k, err := v.Import(t.Context(), importName, creds.NewSecret(tt.giveKey))
			if len(want) == 0 {
				if err != nil {
					t.Fatalf("Import() = %v, want the key Check accepted", err)
				}
				if k.Fingerprint != got.Fingerprint {
					t.Errorf("Import().Fingerprint = %q, want %q of Check", k.Fingerprint, got.Fingerprint)
				}
				return
			}
			e := rpc.AsError(err)
			if e.Data == nil || e.Data.Detail != want[0].Reason || e.Data.Field != want[0].Field {
				t.Errorf("Import() = %v, want detail %s on %s", err, want[0].Reason, want[0].Field)
			}
		})
	}
}

func fingerprintOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func TestImportRestoresOriginalKeyringEntry(t *testing.T) {
	v, store, _ := newVault(t)
	ctx := t.Context()
	k, err := v.Import(ctx, "archives", b64(2))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.SetDefault(Default{ConnID: "c", KeyID: k.ID}); err != nil {
		t.Fatal(err)
	}
	for _, damage := range []string{"missing", "wrong material"} {
		t.Run(damage, func(t *testing.T) {
			scope := creds.KeyScope(k.ID)
			if damage == "missing" {
				if err := store.Remove(ctx, scope, materialName); err != nil {
					t.Fatal(err)
				}
			} else if err := store.Set(ctx, scope, materialName, b64(8)); err != nil {
				t.Fatal(err)
			}
			if _, err := v.Material(ctx, k.ID); err == nil {
				t.Fatal("damaged key was returned")
			}
			if in := v.Check(ctx, &k.Name, b64(2)); len(in.Problems) != 0 {
				t.Fatal(in.Problems)
			}
			restored, err := v.Import(ctx, k.Name, b64(2))
			if err != nil || restored != k || len(v.List()) != 1 {
				t.Fatalf("restored=%+v, err=%v", restored, err)
			}
			got, err := v.Material(ctx, v.DefaultFor("c", "bucket").KeyID)
			if err != nil || !bytes.Equal(got.Bytes(), material(2)) {
				t.Fatal("default key did not recover", err)
			}
		})
	}
}

func TestRunningPlainJobPinsEffectiveBucketDefault(t *testing.T) {
	v, _, _ := newVault(t)
	k, err := v.Import(t.Context(), "seal", b64(7))
	if err != nil {
		t.Fatal(err)
	}
	dest := Default{ConnID: "a", Bucket: "dst"}
	first, ok := v.ReservePlainJob(dest.ConnID, dest.Bucket)
	if !ok {
		t.Fatal("plain bucket refused")
	}
	second, _ := v.ReservePlainJob(dest.ConnID, dest.Bucket)
	first()
	if err := v.SetDefault(Default{ConnID: "a", KeyID: k.ID}); kind(err) != rpc.KindConflict {
		t.Fatal("connection default should conflict", err)
	}
	if err := v.SetDefault(Default{ConnID: "a", Bucket: "other", KeyID: k.ID}); err != nil {
		t.Fatal(err)
	}
	if err := v.SetDefault(dest); err != nil {
		t.Fatal(err)
	}
	if err := v.SetDefault(Default{ConnID: "a", KeyID: k.ID}); err != nil {
		t.Fatal(err)
	}
	if err := v.ClearDefault("a", "dst"); kind(err) != rpc.KindConflict {
		t.Fatal("inherited key should conflict", err)
	}
	second()
	if err := v.ClearDefault("a", "dst"); err != nil {
		t.Fatal(err)
	}
	if _, ok := v.ReservePlainJob("a", "dst"); ok {
		t.Fatal("keyed bucket allowed plain writes")
	}
}

func detail(err error) string {
	if err == nil {
		return ""
	}
	return rpc.AsError(err).Data.Detail
}

// A held key is refused until every hold is released; a release counts once.
func TestDeleteRefusesAHeldKey(t *testing.T) {
	v, _, _ := newVault(t)
	k, _ := v.Import(t.Context(), "a", b64(1))
	if _, err := v.Hold("missing"); kind(err) != rpc.KindNotFound {
		t.Errorf("Hold(missing) = %v, want kind %s", err, rpc.KindNotFound)
	}
	first, err := v.Hold(k.ID)
	if err != nil {
		t.Fatalf("Hold(): %v", err)
	}
	_, second, err := v.HoldMaterial(t.Context(), k.ID)
	if err != nil {
		t.Fatalf("HoldMaterial(): %v", err)
	}
	first()
	first()
	if err := v.CheckUnheld(k.ID); detail(err) != ProblemKeyInUse {
		t.Errorf("CheckUnheld(held once more) = %v, want detail %s", err, ProblemKeyInUse)
	}
	if err := v.Delete(t.Context(), k.ID, nil); detail(err) != ProblemKeyInUse || kind(err) != rpc.KindConflict {
		t.Fatalf("Delete(held) = %v, want conflict %s", err, ProblemKeyInUse)
	}
	if !v.Has(k.ID) {
		t.Fatalf("a refused Delete() removed the key")
	}
	second()
	if err := v.Delete(t.Context(), k.ID, nil); err != nil {
		t.Fatalf("Delete(released): %v", err)
	}
}

// A hold whose material cannot be read is not left behind.
func TestHoldMaterialFailureHoldsNothing(t *testing.T) {
	v, store, _ := newVault(t)
	k, _ := v.Import(t.Context(), "a", b64(1))
	_ = store.Remove(t.Context(), creds.KeyScope(k.ID), materialName)
	if _, release, err := v.HoldMaterial(t.Context(), k.ID); err == nil || release != nil {
		t.Fatalf("HoldMaterial(no material) = %v, release %v; want an error and no release",
			err, release != nil)
	}
	if err := v.CheckUnheld(k.ID); err != nil {
		t.Errorf("CheckUnheld() after a failed HoldMaterial = %v, want nil", err)
	}
}

// What names the key elsewhere is forgotten while the key is out of the list
// and its material still in the keyring: a failure puts the key back.
func TestDeletePutsTheKeyBackWhenForgetFails(t *testing.T) {
	v, store, dir := newVault(t)
	_, _ = v.Import(t.Context(), "first", b64(1))
	k, _ := v.Import(t.Context(), "second", b64(2))
	_, _ = v.Import(t.Context(), "third", b64(3))
	err := v.Delete(t.Context(), k.ID, func(context.Context) error { return errors.New("catalog locked") })
	if kind(err) != rpc.KindInternal {
		t.Fatalf("Delete(forget fails) = %v, want kind %s", err, rpc.KindInternal)
	}
	if _, err := v.Material(t.Context(), k.ID); err != nil {
		t.Errorf("Material after the failed Delete: %v", err)
	}
	reopened, err := Open(dir, store)
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	names := func(list []Key) []string {
		var out []string
		for _, k := range list {
			out = append(out, k.Name)
		}
		return out
	}
	if diff := cmp.Diff([]string{"first", "second", "third"}, names(reopened.List())); diff != "" {
		t.Errorf("keys after the failed Delete mismatch (-want +got):\n%s", diff)
	}
	forgot := false
	err = v.Delete(t.Context(), k.ID, func(context.Context) error {
		forgot = true
		if v.Has(k.ID) {
			t.Errorf("the key is still listed while what names it is forgotten")
		}
		if _, err := store.Get(t.Context(), creds.KeyScope(k.ID), materialName); err != nil {
			t.Errorf("the material is gone before what names the key is forgotten: %v", err)
		}
		return nil
	})
	if err != nil || !forgot || v.Has(k.ID) {
		t.Fatalf("Delete() = %v, forgot %v, listed %v; want nil, true, false", err, forgot, v.Has(k.ID))
	}
}
