package transfer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
)

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("os.Symlink: %v", err) // Windows without the privilege
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("os.MkdirAll: %v", err)
	}
}

func wantNothingToUpload(t *testing.T, res BatchResult, path string) {
	t.Helper()
	if len(res.Errors) != 1 || res.Errors[0].LocalPath != path ||
		res.Errors[0].Error.Data.Detail != DetailNothingToUpload || len(res.Items) != 0 {
		t.Errorf("UploadBatch() = %+v, want only %s refused as %s", res, path, DetailNothingToUpload)
	}
}

// A folder or file the user named through a symbolic link is uploaded under
// the link's name, with what the link points to.
func TestUploadFollowsANamedLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		writeLocal(t, filepath.Join(dir, "data", "a.txt"), "a")
		writeLocal(t, filepath.Join(dir, "data", "sub", "b.txt"), "b")
		writeLocal(t, filepath.Join(dir, "notes.txt"), "n")
		symlink(t, filepath.Join(dir, "data"), filepath.Join(dir, "photos"))
		symlink(t, filepath.Join(dir, "notes.txt"), filepath.Join(dir, "todo"))
		objs := newMemObjects()
		m := NewManager(nil)
		paths := []string{filepath.Join(dir, "photos"), filepath.Join(dir, "todo")}
		res, err := m.UploadBatch(t.Context(), UploadRequest{Open: opener(objs), Prefix: "up"}, paths)
		if err != nil {
			t.Fatalf("UploadBatch(): %v", err)
		}
		synctest.Wait()
		want := []string{"up/photos/a.txt", "up/photos/sub/b.txt", "up/todo"}
		if diff := cmp.Diff(want, objs.keys()); diff != "" {
			t.Errorf("stored keys mismatch (-want +got):\n%s", diff)
		}
		if len(res.Errors) != 0 || len(res.Skipped) != 0 || len(res.SkippedCounts) != 0 {
			t.Errorf("UploadBatch() = %+v, want no errors and nothing skipped", res)
		}
		if got := res.Items[0].LocalPath; got != filepath.Join(dir, "photos", "a.txt") {
			t.Errorf("Items[0].LocalPath = %q, want it under the link the user named", got)
		}
	})
}

// Links inside a folder are not followed, so nothing outside it is read,
// a loop cannot hang the walk, and each link is reported.
func TestUploadSkipsLinksInsideAFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		writeLocal(t, filepath.Join(dir, "outside", "secret.txt"), "secret")
		folder := filepath.Join(dir, "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		symlink(t, filepath.Join(dir, "outside", "secret.txt"), filepath.Join(folder, "file-link"))
		symlink(t, filepath.Join(dir, "outside"), filepath.Join(folder, "dir-link"))
		symlink(t, ".", filepath.Join(folder, "loop"))
		symlink(t, "self", filepath.Join(folder, "self"))
		objs := newMemObjects()
		m := NewManager(nil)
		res, err := m.UploadBatch(t.Context(), UploadRequest{Open: opener(objs)}, []string{folder})
		if err != nil {
			t.Fatalf("UploadBatch(): %v", err)
		}
		synctest.Wait()
		if diff := cmp.Diff([]string{"folder/a.txt"}, objs.keys()); diff != "" {
			t.Errorf("stored keys mismatch (-want +got):\n%s", diff)
		}
		var want []SkippedPath
		for _, name := range []string{"dir-link", "file-link", "loop", "self"} {
			want = append(want, SkippedPath{LocalPath: filepath.Join(folder, name), Reason: SkipSymlink})
		}
		if diff := cmp.Diff(want, res.Skipped); diff != "" {
			t.Errorf("Skipped mismatch (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(map[string]int{SkipSymlink: 4}, res.SkippedCounts); diff != "" {
			t.Errorf("SkippedCounts mismatch (-want +got):\n%s", diff)
		}
	})
}

// An empty folder makes no object: inside a folder it is reported, and a
// folder with no file at all is refused, never an empty success.
func TestUploadReportsEmptyFolders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		folder := filepath.Join(dir, "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		mkdir(t, filepath.Join(folder, "empty", "deeper"))
		empty := filepath.Join(dir, "nothing")
		mkdir(t, empty)
		objs := newMemObjects()
		m := NewManager(nil)
		res, err := m.UploadBatch(t.Context(), UploadRequest{Open: opener(objs)}, []string{folder, empty})
		if err != nil {
			t.Fatalf("UploadBatch(): %v", err)
		}
		synctest.Wait()
		if diff := cmp.Diff([]string{"folder/a.txt"}, objs.keys()); diff != "" {
			t.Errorf("stored keys mismatch (-want +got):\n%s", diff)
		}
		wantNothingToUpload(t, BatchResult{Errors: res.Errors}, empty)
		want := []SkippedPath{
			{LocalPath: filepath.Join(folder, "empty", "deeper"), Reason: SkipEmptyFolder},
			{LocalPath: empty, Reason: SkipEmptyFolder},
		}
		if diff := cmp.Diff(want, res.Skipped); diff != "" {
			t.Errorf("Skipped mismatch (-want +got):\n%s", diff)
		}
	})
}

// A folder whose every entry is skipped is refused with what was skipped;
// the single request says so too.
func TestUploadOfOnlySkippedEntriesIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		writeLocal(t, filepath.Join(dir, "target.txt"), "t")
		folder := filepath.Join(dir, "links")
		mkdir(t, folder)
		symlink(t, filepath.Join(dir, "target.txt"), filepath.Join(folder, "link"))
		objs := newMemObjects()
		m := NewManager(nil)
		res, err := m.UploadBatch(t.Context(), UploadRequest{Open: opener(objs)}, []string{folder})
		if err != nil {
			t.Fatalf("UploadBatch(): %v", err)
		}
		wantNothingToUpload(t, res, folder)
		want := []SkippedPath{{LocalPath: filepath.Join(folder, "link"), Reason: SkipSymlink}}
		if diff := cmp.Diff(want, res.Skipped); diff != "" {
			t.Errorf("Skipped mismatch (-want +got):\n%s", diff)
		}
		if got := res.Errors[0].Error.Data.Params[SkipSymlink]; got != 1 {
			t.Errorf("error params = %v, want 1 %s", res.Errors[0].Error.Data.Params, SkipSymlink)
		}
		_, err = m.Upload(t.Context(), UploadRequest{Open: opener(objs), LocalPath: folder})
		if e := rpc.AsError(err); e.Kind() != rpc.KindValidation || e.Data.Detail != DetailNothingToUpload {
			t.Errorf("Upload() = %v, want %s", err, DetailNothingToUpload)
		}
		if len(objs.keys()) != 0 || objs.closes != 2 {
			t.Errorf("stored %v and closed %d times, want nothing stored and 2 closes", objs.keys(), objs.closes)
		}
	})
}

// The list of skipped entries is capped as conflicts are; the counts are not.
func TestUploadSkippedIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folder := filepath.Join(t.TempDir(), "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		n := conflict.MaxReported + 20
		for i := range n {
			symlink(t, "a.txt", filepath.Join(folder, fmt.Sprintf("link%03d", i)))
		}
		m := NewManager(nil)
		res, err := m.Upload(t.Context(), UploadRequest{Open: opener(newMemObjects()), LocalPath: folder})
		if err != nil {
			t.Fatalf("Upload(): %v", err)
		}
		synctest.Wait()
		if len(res.Skipped) != conflict.MaxReported || !res.SkippedTruncated || res.SkippedCounts[SkipSymlink] != n {
			t.Errorf("Upload() skipped %d (truncated %v), counts %v; want %d listed of %d",
				len(res.Skipped), res.SkippedTruncated, res.SkippedCounts, conflict.MaxReported, n)
		}
	})
}

// While a path waits for the user's decision on conflicts, what it skipped
// is not reported yet: it is when the path is sent again.
func TestUploadHeldForConflictsReportsSkippedLater(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folder := filepath.Join(t.TempDir(), "folder")
		writeLocal(t, filepath.Join(folder, "a.txt"), "a")
		symlink(t, "a.txt", filepath.Join(folder, "link"))
		objs := newMemObjects("folder/a.txt")
		m := NewManager(nil)
		r := UploadRequest{Open: opener(objs)}
		res, err := m.UploadBatch(t.Context(), r, []string{folder})
		if err != nil || len(res.ConflictPaths) != 1 || len(res.Skipped) != 0 {
			t.Fatalf("UploadBatch(ask) = %+v, %v; want the folder held and nothing reported", res, err)
		}
		r.OnConflict = "replace"
		res, err = m.UploadBatch(t.Context(), r, []string{folder})
		synctest.Wait()
		if err != nil || len(res.Items) != 1 || len(res.Skipped) != 1 {
			t.Errorf("UploadBatch(replace) = %+v, %v; want one item and the link skipped", res, err)
		}
	})
}
