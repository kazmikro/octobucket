package transfer

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
)

// uploadChangedAfterPlan plans the upload of path, runs change before any
// of its transfers starts and returns the ended transfers by local path.
func uploadChangedAfterPlan(t *testing.T, objs *memObjects, path string, change func()) map[string]View {
	t.Helper()
	plan, err := prepareUpload(t.Context(), UploadRequest{Open: opener(objs), LocalPath: path}, conflict.Ask)
	if err != nil {
		t.Fatalf("prepareUpload(): %v", err)
	}
	change()
	m := NewManager(nil)
	m.queueUpload(plan, conflict.Ask)
	synctest.Wait()
	views := make(map[string]View)
	for _, v := range m.List() {
		views[v.LocalPath] = v
	}
	return views
}

func wantRefused(t *testing.T, v View, kind, detail string) {
	t.Helper()
	if v.State != StateFailed || v.Error.Kind() != kind || v.Error.Data.Detail != detail {
		t.Errorf("transfer of %s = %s, %+v; want failed, %s %q", v.LocalPath, v.State, v.Error, kind, detail)
	}
}

func wantStored(t *testing.T, objs *memObjects, want map[string]string) {
	t.Helper()
	got := make(map[string]string)
	objs.mu.Lock()
	for k, b := range objs.data {
		got[k] = string(b)
	}
	objs.mu.Unlock()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("stored objects mismatch (-want +got):\n%s", diff)
	}
}

func replaceWithLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatalf("os.Rename: %v", err)
	}
	symlink(t, target, path)
}

// A file of a folder replaced by a link after the folder was listed is not
// followed out of it: its transfer is refused, the others go on.
func TestUploadRefusesAFileReplacedByALink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		outside := filepath.Join(dir, "outside", "secret.txt")
		writeLocal(t, outside, "secret")
		folder := filepath.Join(dir, "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		writeLocal(t, filepath.Join(folder, "b.txt"), "b")
		objs := newMemObjects()
		views := uploadChangedAfterPlan(t, objs, folder, func() {
			replaceWithLink(t, outside, filepath.Join(folder, "a.txt"))
		})
		wantRefused(t, views[filepath.Join(folder, "a.txt")], rpc.KindConflict, DetailLocalFileChanged)
		wantStored(t, objs, map[string]string{"folder/b.txt": "b"})
	})
}

// So is a file whose folder was replaced by a link to another folder.
func TestUploadRefusesAFileUnderAFolderReplacedByALink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		outside := filepath.Join(dir, "outside", "sub")
		writeLocal(t, filepath.Join(outside, "a.txt"), "secret")
		folder := filepath.Join(dir, "folder")
		writeLocal(t, filepath.Join(folder, "sub", "a.txt"), "a")
		writeLocal(t, filepath.Join(folder, "b.txt"), "b")
		objs := newMemObjects()
		views := uploadChangedAfterPlan(t, objs, folder, func() {
			replaceWithLink(t, outside, filepath.Join(folder, "sub"))
		})
		wantRefused(t, views[filepath.Join(folder, "sub", "a.txt")], rpc.KindConflict, DetailLocalFileChanged)
		wantStored(t, objs, map[string]string{"folder/b.txt": "b"})
	})
}

// A new file renamed over the listed one (as editors save) is another file:
// refused rather than uploaded, in a folder and named by the user alike.
func TestUploadRefusesAFileRenamedOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		folder := filepath.Join(dir, "folder")
		inner, named := filepath.Join(folder, "a.txt"), filepath.Join(dir, "notes.txt")
		writeLocal(t, inner, "a")
		writeLocal(t, filepath.Join(folder, "b.txt"), "b")
		writeLocal(t, named, "n")
		renameOver := func(path string) {
			writeLocal(t, path+".new", "new")
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatalf("os.Rename: %v", err)
			}
		}
		objs := newMemObjects()
		views := uploadChangedAfterPlan(t, objs, folder, func() { renameOver(inner) })
		wantRefused(t, views[inner], rpc.KindConflict, DetailLocalFileChanged)
		views = uploadChangedAfterPlan(t, objs, named, func() { renameOver(named) })
		wantRefused(t, views[named], rpc.KindConflict, DetailLocalFileChanged)
		wantStored(t, objs, map[string]string{"folder/b.txt": "b"})
	})
}

func TestUploadOfARemovedFileIsNotFound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folder := filepath.Join(t.TempDir(), "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		writeLocal(t, filepath.Join(folder, "b.txt"), "b")
		objs := newMemObjects()
		views := uploadChangedAfterPlan(t, objs, folder, func() {
			if err := os.Remove(filepath.Join(folder, "a.txt")); err != nil {
				t.Fatalf("os.Remove: %v", err)
			}
		})
		wantRefused(t, views[filepath.Join(folder, "a.txt")], rpc.KindNotFound, "")
		wantStored(t, objs, map[string]string{"folder/b.txt": "b"})
	})
}

// A file written to in place is still the listed file: it is uploaded.
func TestUploadOfAnUnchangedFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folder := filepath.Join(t.TempDir(), "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		writeLocal(t, filepath.Join(folder, "sub", "b.txt"), "b")
		objs := newMemObjects()
		views := uploadChangedAfterPlan(t, objs, folder, func() {
			writeLocal(t, filepath.Join(folder, "a.txt"), "a2")
		})
		for p, v := range views {
			if v.State != StateDone {
				t.Errorf("transfer of %s = %s, %+v; want done", p, v.State, v.Error)
			}
		}
		wantStored(t, objs, map[string]string{"folder/a.txt": "a2", "folder/sub/b.txt": "b"})
	})
}
