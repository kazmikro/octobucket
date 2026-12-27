//go:build linux || darwin

package transfer

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

// A pipe is skipped and reported inside a folder; named by the user, it is
// refused rather than opened (reading it could block forever).
func TestUploadSkipsSpecialFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		folder := filepath.Join(dir, "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		inner, fifo := filepath.Join(folder, "pipe"), filepath.Join(dir, "pipe")
		for _, p := range []string{inner, fifo} {
			if err := syscall.Mkfifo(p, 0o644); err != nil {
				t.Skipf("syscall.Mkfifo: %v", err)
			}
		}
		objs := newMemObjects()
		m := NewManager(nil)
		res, err := m.UploadBatch(t.Context(), UploadRequest{Open: opener(objs)}, []string{folder, fifo})
		if err != nil {
			t.Fatalf("UploadBatch(): %v", err)
		}
		synctest.Wait()
		if diff := cmp.Diff([]string{"folder/a.txt"}, objs.keys()); diff != "" {
			t.Errorf("stored keys mismatch (-want +got):\n%s", diff)
		}
		wantNothingToUpload(t, BatchResult{Errors: res.Errors}, fifo)
		want := []SkippedPath{
			{LocalPath: inner, Reason: SkipSpecial},
			{LocalPath: fifo, Reason: SkipSpecial},
		}
		if diff := cmp.Diff(want, res.Skipped); diff != "" {
			t.Errorf("Skipped mismatch (-want +got):\n%s", diff)
		}
	})
}

// A folder that cannot be read refuses its path with an error; the other
// paths of the batch still go.
func TestUploadRefusesAnUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any folder")
	}
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		folder := filepath.Join(dir, "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		locked := filepath.Join(folder, "locked")
		writeLocal(t, filepath.Join(locked, "b.txt"), "b")
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatalf("os.Chmod: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		other := filepath.Join(dir, "other.txt")
		writeLocal(t, other, "o")
		objs := newMemObjects()
		m := NewManager(nil)
		res, err := m.UploadBatch(t.Context(), UploadRequest{Open: opener(objs)}, []string{folder, other})
		if err != nil {
			t.Fatalf("UploadBatch(): %v", err)
		}
		synctest.Wait()
		if len(res.Errors) != 1 || res.Errors[0].LocalPath != folder || res.Errors[0].Error.Kind() != rpc.KindInternal {
			t.Errorf("UploadBatch() errors = %+v, want the folder refused", res.Errors)
		}
		if diff := cmp.Diff([]string{"other.txt"}, objs.keys()); diff != "" {
			t.Errorf("stored keys mismatch (-want +got):\n%s", diff)
		}
	})
}
