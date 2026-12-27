package sftpx

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"octobucket/backend/internal/source"
)

type firstRead func([]byte) (int, error)

func (r firstRead) Read(p []byte) (int, error) { return r(p) }

func TestWriteNewPreservesLateDestination(t *testing.T) {
	f := protocolFiles(t)
	target := filepath.Join(f.base, "name")
	r := firstRead(func(p []byte) (int, error) {
		// The temporary file is open but the destination is still free.
		if err := os.WriteFile(target, []byte("late"), 0600); err != nil {
			return 0, err
		}
		return copy(p, "requested"), io.EOF
	})
	if err := f.WriteNew(t.Context(), "name", r); !errors.Is(err, source.ErrExists) {
		t.Fatalf("WriteNew=%v, want conflict", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "late" {
		t.Fatalf("late file: %q, %v", got, err)
	}
	if err := f.WriteNew(t.Context(), "new", strings.NewReader("requested")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(f.base, "new")); err != nil || string(got) != "requested" {
		t.Fatalf("new file: %q, %v", got, err)
	}
	if entries, err := os.ReadDir(f.base); err != nil || len(entries) != 2 {
		t.Fatalf("files after publication: %v, %v", entries, err)
	}
}
