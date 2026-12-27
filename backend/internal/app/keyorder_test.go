package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// brokenKeyring fails to remove the secrets of the scopes it is told to.
type brokenKeyring struct {
	creds.Store

	mu     sync.Mutex
	broken map[creds.Scope]bool
}

func newBrokenKeyring() *brokenKeyring {
	return &brokenKeyring{Store: creds.NewMemory(), broken: make(map[creds.Scope]bool)}
}

func (s *brokenKeyring) breakScope(scope creds.Scope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broken[scope] = true
}

func (s *brokenKeyring) Remove(ctx context.Context, scope creds.Scope, name string) error {
	s.mu.Lock()
	broken := s.broken[scope]
	s.mu.Unlock()
	if broken {
		return errors.New("keyring locked")
	}
	return s.Store.Remove(ctx, scope, name)
}

// breakCatalog makes every change of the key places of the catalog in dir fail.
func breakCatalog(t *testing.T, dir string) (repair func()) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "catalog.db"))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.ExecContext(t.Context(), `CREATE TRIGGER broken BEFORE DELETE ON key_places
		BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	if err != nil {
		t.Fatalf("CREATE TRIGGER: %v", err)
	}
	return func() {
		if _, err := db.ExecContext(t.Context(), "DROP TRIGGER broken"); err != nil {
			t.Fatalf("DROP TRIGGER: %v", err)
		}
	}
}

// When the catalog cannot forget the key, the key stays as it was, listed
// and usable: no record is left naming a key that is gone.
func TestDeleteKeyKeepsTheKeyWhenTheCatalogFails(t *testing.T) {
	dir := t.TempDir()
	store := creds.NewMemory()
	a := newKeyAppIn(t, dir, store)
	k := keyWithObjects(t, a, 2)
	repair := breakCatalog(t, dir)
	confirmed := keyDeleteParams{ID: k.ID, ConfirmObjects: 2, ConfirmPlaces: 1}
	_, err := a.deleteKey(t.Context(), confirmed)
	if rpc.AsError(err).Kind() != rpc.KindInternal || !strings.Contains(err.Error(), "the key was not deleted") {
		t.Fatalf("deleteKey(catalog fails) = %v, want internal: the key was not deleted", err)
	}
	if _, err := a.keys.Material(t.Context(), k.ID); err != nil {
		t.Errorf("Material after the failed delete: %v", err)
	}
	reopened, err := keys.Open(dir, store)
	if err != nil || !reopened.Has(k.ID) {
		t.Errorf("keys.json after the failed delete has the key: %v (%v), want true", reopened.Has(k.ID), err)
	}
	if got := knownObjects(t, a, k.ID); got != 2 {
		t.Errorf("knownObjects after the failed delete = %d, want 2", got)
	}
	repair()
	if _, err := a.deleteKey(t.Context(), confirmed); err != nil {
		t.Fatalf("deleteKey(catalog repaired): %v", err)
	}
}

// When the keyring keeps the material, the key is deleted all the same and
// its records are marked: the error says what was left behind.
func TestDeleteKeyWhenTheKeyringFails(t *testing.T) {
	store := newBrokenKeyring()
	a := newKeyAppIn(t, t.TempDir(), store)
	k := keyWithObjects(t, a, 2)
	store.breakScope(creds.KeyScope(k.ID))
	_, err := a.deleteKey(t.Context(), keyDeleteParams{ID: k.ID, ConfirmObjects: 2, ConfirmPlaces: 1})
	if err == nil || !strings.Contains(err.Error(), "material could not be removed from the keyring") {
		t.Fatalf("deleteKey(keyring fails) = %v, want the material left in the keyring", err)
	}
	if a.keys.Has(k.ID) {
		t.Errorf("the key is still listed")
	}
	sum, err := a.catalog.Summary(t.Context(), "c", "b", "")
	if err != nil || sum[source.EncryptionNoKey] != 2 || sum[source.EncryptionCustomerKey] != 0 {
		t.Errorf("Summary after the delete = %v (%v), want 2 %s", sum, err, source.EncryptionNoKey)
	}
	if places, _ := a.catalog.KeyPlaces(t.Context()); len(places[k.ID]) != 0 {
		t.Errorf("places of the deleted key = %+v, want none", places[k.ID])
	}
}

// A connection removed while the keyring keeps its secrets is removed all the
// same: its key defaults go and its keyed objects stay with the key, so the
// key can be deleted later; the error says what was left.
func TestDeleteConnectionWhenTheKeyringFails(t *testing.T) {
	store := newBrokenKeyring()
	a := newKeyAppIn(t, t.TempDir(), store)
	secret := "secret"
	c, err := a.conns.Create(t.Context(), conn.Input{Name: "s3", Provider: minio.ID,
		Settings: json.RawMessage(`{"endpoint":"https://127.0.0.1:1","accessKeyId":"AK"}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	k := importTestKey(t, a, "Main", "a1")
	if err := a.keys.SetDefault(keys.Default{ConnID: c.ID, Bucket: "b", KeyID: k.ID}); err != nil {
		t.Fatalf("SetDefault(): %v", err)
	}
	e := catalog.Entry{Ref: catalog.Ref{Key: "a"}, ETag: "e", Mode: source.EncryptionCustomerKey, KeyID: k.ID}
	if err := a.catalog.RecordWrite(t.Context(), c.ID, "b", e); err != nil {
		t.Fatalf("RecordWrite: %v", err)
	}
	store.breakScope(creds.ConnectionScope(c.ID))
	_, err = a.deleteConnection(t.Context(), idParams{ID: c.ID})
	if rpc.AsError(err).Data.Detail != conn.DetailSecretsLeft {
		t.Fatalf("deleteConnection(keyring fails) = %v, want detail %s", err, conn.DetailSecretsLeft)
	}
	if _, err := a.conns.Get(c.ID); rpc.AsError(err).Kind() != rpc.KindNotFound {
		t.Errorf("Get(removed connection) = %v, want not found", err)
	}
	if d := a.keys.Defaults(c.ID); len(d) != 0 {
		t.Errorf("defaults of the removed connection = %+v, want none", d)
	}
	got := keyListed(t, a, k.ID)
	if len(got.Places) != 1 || !got.Places[0].Removed || got.KnownObjects != 1 {
		t.Fatalf("key.list after the removal = %+v, want 1 object of a removed connection", got)
	}
	if _, err := a.deleteKey(t.Context(), keyDeleteParams{ID: k.ID, ConfirmObjects: 1, ConfirmPlaces: 1}); err != nil {
		t.Errorf("deleteKey(): %v", err)
	}
}

// A default of a connection that no longer exists (its removal could not
// save keys.json) does not keep its key from being deleted.
func TestDeleteKeyForgetsDefaultsOfRemovedConnections(t *testing.T) {
	a, _ := newKeyApp(t)
	k := importTestKey(t, a, "Main", "a1")
	if err := a.keys.SetDefault(keys.Default{ConnID: "gone", Bucket: "b", KeyID: k.ID}); err != nil {
		t.Fatalf("SetDefault(): %v", err)
	}
	if got := keyListed(t, a, k.ID); len(got.Uses) != 0 {
		t.Fatalf("uses of the key = %+v, want none: the connection is gone", got.Uses)
	}
	if _, err := a.deleteKey(t.Context(), keyDeleteParams{ID: k.ID}); err != nil {
		t.Fatalf("deleteKey(): %v", err)
	}
	if d := a.keys.Defaults("gone"); len(d) != 0 {
		t.Errorf("defaults of the removed connection = %+v, want none", d)
	}
}
