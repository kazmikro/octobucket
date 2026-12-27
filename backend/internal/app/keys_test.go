package app

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/encryption"
	"octobucket/backend/internal/jobs"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// key.check keeps nothing of a key but teaches a whole one to the redactor,
// as key.import does: a copy that reaches a log record later is cut out.
func TestCheckKeyRedactsAWholeKey(t *testing.T) {
	store := creds.NewMemory()
	v, err := keys.Open(t.TempDir(), store)
	if err != nil {
		t.Fatalf("keys.Open: %v", err)
	}
	a := &App{keys: v, redactor: creds.NewRedactor()}
	whole := strings.Repeat("ab", 32)
	partial := strings.Repeat("cd", 24)
	for _, key := range []string{whole, partial} {
		if _, err := a.checkKey(t.Context(), keyCheckParams{Key: key}); err != nil {
			t.Fatalf("checkKey(%d characters): %v", len(key), err)
		}
	}
	if got := a.redactor.Redact("key " + whole); strings.Contains(got, whole) {
		t.Errorf("Redact(whole key) = %q, want the key cut out", got)
	}
	if got := a.redactor.Redact(partial); got != partial {
		t.Errorf("Redact(text that is no key) = %q, want it unchanged", got)
	}
	if n := len(store.Dump()); n != 0 {
		t.Errorf("keyring holds %d entries after key.check, want 0", n)
	}
	if n := len(v.List()); n != 0 {
		t.Errorf("vault holds %d keys after key.check, want 0", n)
	}
}

func newKeyApp(t *testing.T) (*App, *creds.Memory) {
	t.Helper()
	store := creds.NewMemory()
	return newKeyAppIn(t, t.TempDir(), store), store
}

// newKeyAppIn is newKeyApp with its state in dir and its keyring store.
func newKeyAppIn(t *testing.T, dir string, store creds.Store) *App {
	t.Helper()
	reg := builtin.DebugRegistry()
	m, err := conn.Open(dir, store, reg)
	if err != nil {
		t.Fatalf("conn.Open: %v", err)
	}
	v, err := keys.Open(dir, store)
	if err != nil {
		t.Fatalf("keys.Open: %v", err)
	}
	c, err := catalog.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("catalog.Open: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	j, err := jobs.Open(dir, m, nil, reg, v, nil)
	if err != nil {
		t.Fatalf("jobs.Open: %v", err)
	}
	t.Cleanup(j.Shutdown)
	return &App{
		conns: m, keys: v, catalog: c, checker: encryption.NewChecker(c, v, nil), jobs: j,
		redactor: creds.NewRedactor(), log: slog.New(slog.DiscardHandler),
	}
}

func importTestKey(t *testing.T, a *App, name, hexByte string) keys.Key {
	t.Helper()
	k, err := a.keys.Import(t.Context(), name, creds.NewSecret(strings.Repeat(hexByte, 32)))
	if err != nil {
		t.Fatalf("Import(%s): %v", name, err)
	}
	return k
}

func knownObjects(t *testing.T, a *App, keyID string) int {
	t.Helper()
	list, err := a.listKeys(t.Context(), rpc.Empty{})
	if err != nil {
		t.Fatalf("listKeys: %v", err)
	}
	for _, k := range list.Items {
		if k.ID == keyID {
			return k.KnownObjects
		}
	}
	t.Fatalf("listKeys has no key %s", keyID)
	return 0
}

// keyWithObjects imports a key that was the default of bucket c/b while that
// many objects were uploaded there, and is not any more: the Keys page shows
// it as not assigned.
func keyWithObjects(t *testing.T, a *App, objects int) keys.Key {
	t.Helper()
	ctx := t.Context()
	k := importTestKey(t, a, "Old", "a1")
	if err := a.keys.SetDefault(keys.Default{ConnID: "c", Bucket: "b", KeyID: k.ID}); err != nil {
		t.Fatalf("SetDefault(old): %v", err)
	}
	for i := range objects {
		e := catalog.Entry{Ref: catalog.Ref{Key: fmt.Sprintf("doc-%d", i)}, ETag: "e",
			Mode: source.EncryptionCustomerKey, KeyID: k.ID}
		if err := a.catalog.RecordWrite(ctx, "c", "b", e); err != nil {
			t.Fatalf("RecordWrite: %v", err)
		}
	}
	next := importTestKey(t, a, "New", "b2")
	if err := a.keys.SetDefault(keys.Default{ConnID: "c", Bucket: "b", KeyID: next.ID}); err != nil {
		t.Fatalf("SetDefault(new): %v", err)
	}
	if got := knownObjects(t, a, k.ID); got != objects {
		t.Fatalf("knownObjects(old) = %d, want %d", got, objects)
	}
	if got := knownObjects(t, a, next.ID); got != 0 {
		t.Fatalf("knownObjects(new) = %d, want 0", got)
	}
	return k
}

func TestDeleteKeyRefusesUnconfirmedObjects(t *testing.T) {
	tests := []struct {
		name              string
		giveConfirm       int
		giveConfirmPlaces int
	}{
		{"not confirmed", 0, 0},
		{"stale count", 1, 1},
		{"count too high", 3, 1},
		{"places not confirmed", 2, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _ := newKeyApp(t)
			k := keyWithObjects(t, a, 2)
			_, err := a.deleteKey(t.Context(), keyDeleteParams{
				ID: k.ID, ConfirmObjects: tt.giveConfirm, ConfirmPlaces: tt.giveConfirmPlaces,
			})
			e := rpc.AsError(err)
			if e.Kind() != rpc.KindConflict || e.Data.Detail != keys.ProblemKnownObjects ||
				e.Data.Params["objects"] != 2 || e.Data.Params["places"] != 1 {
				t.Fatalf("deleteKey = %v, want conflict %s with objects 2 in 1 place",
					err, keys.ProblemKnownObjects)
			}
			if _, err := a.keys.Material(t.Context(), k.ID); err != nil {
				t.Errorf("Material after a refused delete: %v", err)
			}
			if got := knownObjects(t, a, k.ID); got != 2 {
				t.Errorf("knownObjects after a refused delete = %d, want 2", got)
			}
		})
	}
}

func TestDeleteKeyConfirmedOrWithoutObjects(t *testing.T) {
	tests := []struct {
		name              string
		giveObjects       int
		giveConfirm       int
		giveConfirmPlaces int
	}{
		{"no known objects", 0, 0, 0},
		{"confirmed", 2, 2, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, store := newKeyApp(t)
			ctx := t.Context()
			k := keyWithObjects(t, a, tt.giveObjects)
			_, err := a.deleteKey(ctx, keyDeleteParams{
				ID: k.ID, ConfirmObjects: tt.giveConfirm, ConfirmPlaces: tt.giveConfirmPlaces,
			})
			if err != nil {
				t.Fatalf("deleteKey: %v", err)
			}
			if a.keys.Has(k.ID) {
				t.Errorf("the key is still in the vault")
			}
			if n := len(store.Dump()); n != 1 {
				t.Errorf("keyring holds %d entries, want 1 (the new key)", n)
			}
			// The objects are still known to need a key the application lacks.
			sum, err := a.catalog.Summary(ctx, "c", "b", "")
			if err != nil {
				t.Fatalf("Summary: %v", err)
			}
			if sum[source.EncryptionNoKey] != tt.giveObjects || sum[source.EncryptionCustomerKey] != 0 {
				t.Errorf("Summary after the delete = %v, want %d %s",
					sum, tt.giveObjects, source.EncryptionNoKey)
			}
		})
	}
}

// keyListed returns the key.list item of a key.
func keyListed(t *testing.T, a *App, keyID string) keyView {
	t.Helper()
	list, err := a.listKeys(t.Context(), rpc.Empty{})
	if err != nil {
		t.Fatalf("listKeys: %v", err)
	}
	for _, k := range list.Items {
		if k.ID == keyID {
			return k
		}
	}
	t.Fatalf("listKeys has no key %s", keyID)
	return keyView{}
}

// Removing a connection (to add it again with other credentials, say) does
// not make its key look unused: key.list still counts the objects it knew
// there, under the connection's name, and key.delete wants them confirmed.
func TestRemovedConnectionKeepsItsKeyedObjects(t *testing.T) {
	a, connID, k := newHeldApp(t)
	ctx := t.Context()
	for _, key := range []string{"a", "b"} {
		e := catalog.Entry{Ref: catalog.Ref{Key: key}, ETag: "e", Mode: source.EncryptionCustomerKey, KeyID: k.ID}
		if err := a.catalog.RecordWrite(ctx, connID, "b", e); err != nil {
			t.Fatalf("RecordWrite: %v", err)
		}
	}
	before, err := a.connectionKeyedObjects(ctx, idParams{ID: connID})
	if err != nil {
		t.Fatalf("connectionKeyedObjects: %v", err)
	}
	wantBefore := connectionKeyedObjects{Objects: 2, Keys: []keyCount{{ID: k.ID, Name: "Main", Objects: 2}}}
	if diff := cmp.Diff(wantBefore, before); diff != "" {
		t.Errorf("connectionKeyedObjects() mismatch (-want +got):\n%s", diff)
	}
	if _, err := a.deleteConnection(ctx, idParams{ID: connID}); err != nil {
		t.Fatalf("deleteConnection: %v", err)
	}
	got := keyListed(t, a, k.ID)
	want := []keyPlace{{ConnID: connID, Bucket: "b", Objects: 2, Removed: true,
		ConnectionName: "s3", Where: "127.0.0.1:1"}}
	if diff := cmp.Diff(want, got.Places); diff != "" || got.KnownObjects != 2 || len(got.Uses) != 0 {
		t.Errorf("key.list after the connection was removed = %+v, "+
			"want 2 objects and no use; places (-want +got):\n%s", got, diff)
	}
	_, err = a.deleteKey(ctx, keyDeleteParams{ID: k.ID})
	if e := rpc.AsError(err); e.Data.Detail != keys.ProblemKnownObjects || e.Data.Params["objects"] != 2 {
		t.Fatalf("deleteKey(unconfirmed) = %v, want %s with objects 2", err, keys.ProblemKnownObjects)
	}
	if _, err := a.deleteKey(ctx, keyDeleteParams{ID: k.ID, ConfirmObjects: 2, ConfirmPlaces: 1}); err != nil {
		t.Fatalf("deleteKey(confirmed): %v", err)
	}
	places, err := a.catalog.KeyPlaces(ctx)
	if err != nil || len(places) != 0 {
		t.Errorf("KeyPlaces() after the confirmed delete = %v, %v; want none", places, err)
	}
}

// Objects of a versioned bucket are replaced or deleted while older versions
// encrypted with the key stay: the bucket keeps counting as a place of the
// key, without a number, and key.delete wants it confirmed.
func TestDeleteKeyOfReplacedObjects(t *testing.T) {
	a, _ := newKeyApp(t)
	ctx := t.Context()
	k := keyWithObjects(t, a, 2)
	for _, key := range []string{"doc-0", "doc-1"} {
		e := catalog.Entry{Ref: catalog.Ref{Key: key, VersionID: "plain-" + key}, ETag: "p"}
		if err := a.catalog.RecordWrite(ctx, "c", "b", e); err != nil {
			t.Fatalf("RecordWrite(unkeyed): %v", err)
		}
	}
	if err := a.catalog.Prune(ctx, "c", "b", "", "", "", nil); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	got := keyListed(t, a, k.ID)
	want := []keyPlace{{ConnID: "c", Bucket: "b"}}
	if diff := cmp.Diff(want, got.Places); diff != "" || got.KnownObjects != 0 {
		t.Fatalf("key.list after the objects were replaced = %+v; places (-want +got):\n%s", got, diff)
	}
	_, err := a.deleteKey(ctx, keyDeleteParams{ID: k.ID})
	if e := rpc.AsError(err); e.Data.Detail != keys.ProblemKnownObjects ||
		e.Data.Params["objects"] != 0 || e.Data.Params["places"] != 1 {
		t.Fatalf("deleteKey(unconfirmed) = %v, want %s with objects 0 in 1 place",
			err, keys.ProblemKnownObjects)
	}
	if _, err := a.deleteKey(ctx, keyDeleteParams{ID: k.ID, ConfirmPlaces: 1}); err != nil {
		t.Fatalf("deleteKey(confirmed): %v", err)
	}
}
