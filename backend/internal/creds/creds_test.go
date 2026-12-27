package creds

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestScopesKeepEntriesApart(t *testing.T) {
	ctx := t.Context()
	store := NewMemory()
	conn, key := ConnectionScope("0a1b2c3d"), KeyScope("0a1b2c3d")
	if err := store.Set(ctx, conn, "secret", NewSecret("connection")); err != nil {
		t.Fatalf("Set(connection scope): %v", err)
	}
	if err := store.Set(ctx, key, "secret", NewSecret("encryption")); err != nil {
		t.Fatalf("Set(key scope): %v", err)
	}

	// Keyrings filled by earlier releases hold "<connection id>/<name>".
	entries := slices.Sorted(maps.Keys(store.Dump()))
	want := []string{"0a1b2c3d/secret", "key:0a1b2c3d/secret"}
	if diff := cmp.Diff(want, entries); diff != "" {
		t.Fatalf("Dump() entries mismatch (-want +got):\n%s", diff)
	}
	if err := store.Remove(ctx, conn, "secret"); err != nil {
		t.Fatalf("Remove(): %v", err)
	}
	if _, err := store.Get(ctx, conn, "secret"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(removed secret) = %v, want ErrNotFound", err)
	}
	got, err := store.Get(ctx, key, "secret")
	if err != nil {
		t.Fatalf("Get(key scope): %v", err)
	}
	if got.Reveal() != "encryption" {
		t.Errorf("Get(key scope) = %q, want %q", got.Reveal(), "encryption")
	}
}
