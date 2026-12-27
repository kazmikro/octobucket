package testdir

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/source/sourcetest"
)

func openFiles(t *testing.T, root string) source.Files {
	t.Helper()
	raw, err := json.Marshal(Settings{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	f, err := Runtime{}.Files(context.Background(), source.Target{Settings: raw})
	if err != nil {
		t.Fatalf("Files() = %v", err)
	}
	return f
}

func TestFilesContract(t *testing.T) {
	sourcetest.RunFiles(t, func(t *testing.T) source.Files {
		return openFiles(t, t.TempDir())
	}, sourcetest.WithSameRoot(func(t *testing.T, f source.Files) source.Files {
		fs, ok := f.(*files)
		if !ok {
			t.Fatalf("Files() = %T, want *files", f)
		}
		return openFiles(t, fs.root)
	}), sourcetest.WithDenied(func(t *testing.T) source.Files {
		if os.Geteuid() == 0 {
			t.Skip("root ignores folder permissions")
		}
		root := t.TempDir()
		if err := os.Chmod(root, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
		return openFiles(t, root)
	}), sourcetest.WithLock(func(t *testing.T, f source.Files) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores folder permissions")
		}
		fs, ok := f.(*files)
		if !ok {
			t.Fatalf("Files() = %T, want *files", f)
		}
		if err := os.Chmod(fs.root, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(fs.root, 0o755) })
	}), sourcetest.WithSymlink(func(t *testing.T, f source.Files, link, target string) {
		fs, ok := f.(*files)
		if !ok {
			t.Fatalf("Files() = %T, want *files", f)
		}
		if err := os.Symlink(target, filepath.Join(fs.root, filepath.FromSlash(link))); err != nil {
			t.Skipf("Symlink() = %v", err)
		}
	}))
}

// The core reaches the files of the kind as source.Objects through fsops.
func TestObjectsContract(t *testing.T) {
	sourcetest.RunObjects(t, func(t *testing.T) source.Objects {
		root := t.TempDir()
		return fsops.NewObjects(func(context.Context) (source.Files, error) {
			return openFiles(t, root), nil
		})
	}, sourcetest.WithSinglePage(), sourcetest.WithPathKeys())
}
