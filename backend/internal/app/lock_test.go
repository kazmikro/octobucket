package app

import (
	"errors"
	"io"
	"os"
	"testing"

	"octobucket/backend/internal/config"
	"octobucket/backend/internal/rpc"
)

func TestNewRefusesALockedConfigDir(t *testing.T) {
	dir := t.TempDir()
	open := func() (*App, error) {
		return New(rpc.NewServer(io.Discard), Config{
			ConfigDir: dir, Providers: wireRegistry(t), Keyring: "memory", Debug: true,
		})
	}
	first, err := open()
	if err != nil {
		t.Fatalf("first New: %v", err)
	}
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(); !errors.Is(err, config.ErrLocked) {
		first.Close()
		t.Fatalf("second New on the same directory: %v, want config.ErrLocked", err)
	}
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("the refused New changed the config directory: %v → %v", before, after)
	}
	first.Close()

	again, err := open()
	if err != nil {
		t.Fatalf("New after Close: %v", err)
	}
	again.Close()
}
