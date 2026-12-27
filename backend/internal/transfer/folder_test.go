package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

func TestLocalTree(t *testing.T) {
	tests := []struct {
		name        string
		giveGOOS    string
		giveKeys    []string
		wantFiles   []string
		wantDirs    []string
		wantSkipped []SkippedKey
		wantSelf    bool
	}{
		{
			name:      "nested files and folders",
			giveGOOS:  "linux",
			giveKeys:  []string{"p/", "p/a.txt", "p/empty/", "p/sub/deep/b.txt"},
			wantFiles: []string{"a.txt", "sub/deep/b.txt"},
			wantDirs:  []string{"empty", "sub", "sub/deep"},
			wantSelf:  true,
		},
		{
			name:        "elements that name no place",
			giveGOOS:    "linux",
			giveKeys:    []string{"p//a", "p/./b", "p/x/../c", "p/ok"},
			wantFiles:   []string{"ok"},
			wantSkipped: []SkippedKey{{"p/./b", SkipBadKey}, {"p//a", SkipBadKey}, {"p/x/../c", SkipBadKey}},
		},
		{
			name:        "names windows cannot store",
			giveGOOS:    "windows",
			giveKeys:    []string{"p/a:b", "p/CON/x", "p/ok.txt", "p/dot./y"},
			wantFiles:   []string{"ok.txt"},
			wantSkipped: []SkippedKey{{"p/CON/x", SkipBadName}, {"p/a:b", SkipBadName}, {"p/dot./y", SkipBadName}},
		},
		{
			name:      "names linux can store",
			giveGOOS:  "linux",
			giveKeys:  []string{"p/a:b"},
			wantFiles: []string{"a:b"},
		},
		{
			name:        "a file where a folder is",
			giveGOOS:    "linux",
			giveKeys:    []string{"p/x", "p/x/y", "p/m", "p/m/"},
			wantFiles:   []string{"x/y"},
			wantDirs:    []string{"m", "x"},
			wantSkipped: []SkippedKey{{"p/m", SkipFileFolderClash}, {"p/x", SkipFileFolderClash}},
		},
		{
			name:        "case ignored",
			giveGOOS:    "darwin",
			giveKeys:    []string{"p/A/b", "p/a/c", "p/Read.me", "p/read.me", "p/A/B"},
			wantFiles:   []string{"A/b", "Read.me"},
			wantDirs:    []string{"A"},
			wantSkipped: []SkippedKey{{"p/A/B", SkipCaseClash}, {"p/a/c", SkipCaseClash}, {"p/read.me", SkipCaseClash}},
		},
		{
			name:      "case kept",
			giveGOOS:  "linux",
			giveKeys:  []string{"p/Read.me", "p/read.me"},
			wantFiles: []string{"Read.me", "read.me"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs := make([]source.Object, 0, len(tt.giveKeys))
			for _, k := range tt.giveKeys {
				objs = append(objs, source.Object{Key: k})
			}
			got := localTree(tt.giveGOOS, "p/", objs)
			var files []string
			for _, f := range got.files {
				files = append(files, f.rel)
			}
			slices.Sort(files)
			skipped, _, _ := reportSkippedKeys(got.skipped)
			if len(skipped) == 0 {
				skipped = nil
			}
			if diff := cmp.Diff(tt.wantFiles, files); diff != "" {
				t.Errorf("files mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantDirs, got.dirs); diff != "" {
				t.Errorf("dirs mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantSkipped, skipped); diff != "" {
				t.Errorf("skipped mismatch (-want +got):\n%s", diff)
			}
			if got.self != tt.wantSelf {
				t.Errorf("self = %v, want %v", got.self, tt.wantSelf)
			}
		})
	}
}

func TestFolderName(t *testing.T) {
	tests := []struct {
		givePrefix string
		want       string
		wantErr    bool
	}{
		{"photos/", "photos", false},
		{"a/b/photos/", "photos", false},
		{"photos", "", true},
		{"", "", true},
		{"/", "", true},
		{"a/../", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.givePrefix, func(t *testing.T) {
			got, err := folderName("linux", tt.givePrefix)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("folderName(%q) = %q, %v; want %q, error %v", tt.givePrefix, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// listSorted lists memObjects in key order, as storages do.
func listSorted(ctx context.Context, objs source.Objects, prefix string, page func([]source.Object) error) error {
	p, err := objs.List(ctx, source.ListRequest{Prefix: prefix, Recursive: true})
	if err != nil {
		return err
	}
	slices.SortFunc(p.Objects, func(a, b source.Object) int { return strings.Compare(a.Key, b.Key) })
	return page(p.Objects)
}

// accesses records how a folder download asked to read its objects.
type accesses struct {
	mu       sync.Mutex
	keys     []string
	found    []string
	released int
}

func (a *accesses) access(_ context.Context, _ source.Objects, key string) (ObjectAccess, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.keys = append(a.keys, key)
	return ObjectAccess{
		Found: func(info source.ObjectInfo) {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.found = append(a.found, info.Key)
		},
		Release: func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.released++
		},
	}, nil
}

// A folder goes into a new folder under a free name, with its subfolders,
// empty ones included; what cannot be placed is reported.
func TestDownloadFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folder := t.TempDir()
		writeLocal(t, filepath.Join(folder, "photos", "old.txt"), "mine")
		objs := newMemObjects()
		for k, v := range map[string]string{
			"photos/": "", "photos/a.txt": "a", "photos/empty/": "", "photos/sub/b.txt": "bb",
			"photos/x": "file", "photos/x/y": "y", "photos/bad//k": "k",
		} {
			objs.data[k] = []byte(v)
		}
		var acc accesses
		m := NewManager(nil)
		res, err := m.DownloadFolder(t.Context(), DownloadFolderRequest{
			ConnID: "c", Bucket: "b", Prefix: "photos/", Folder: folder,
			Open: opener(objs), List: listSorted, Access: acc.access,
		})
		if err != nil {
			t.Fatalf("DownloadFolder(): %v", err)
		}
		synctest.Wait()
		root := filepath.Join(folder, "photos (1)")
		if res.LocalPath != root {
			t.Errorf("LocalPath = %s, want %s", res.LocalPath, root)
		}
		for rel, want := range map[string]string{"a.txt": "a", "sub/b.txt": "bb", "x/y": "y"} {
			got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
			if err != nil || string(got) != want {
				t.Errorf("%s = %q (%v), want %q", rel, got, err, want)
			}
		}
		if st, err := os.Stat(filepath.Join(root, "empty")); err != nil || !st.IsDir() {
			t.Errorf("empty folder: %v, want made", err)
		}
		if got, _ := os.ReadFile(filepath.Join(folder, "photos", "old.txt")); string(got) != "mine" {
			t.Errorf("the folder on disk changed: old.txt = %q", got)
		}
		wantSkipped := []SkippedKey{{"photos/bad//k", SkipBadKey}, {"photos/x", SkipFileFolderClash}}
		if diff := cmp.Diff(wantSkipped, res.Skipped); diff != "" {
			t.Errorf("Skipped mismatch (-want +got):\n%s", diff)
		}
		wantKeys := []string{"photos/a.txt", "photos/sub/b.txt", "photos/x/y"}
		if diff := cmp.Diff(wantKeys, viewKeys(res.Items)); diff != "" {
			t.Errorf("Items mismatch (-want +got):\n%s", diff)
		}
		slices.Sort(acc.keys)
		slices.Sort(acc.found)
		if !slices.Equal(acc.keys, wantKeys) || !slices.Equal(acc.found, wantKeys) || acc.released != 3 {
			t.Errorf("accessed %v, found %v, released %d; want %v for both, 3", acc.keys, acc.found, acc.released, wantKeys)
		}
		for _, v := range m.List() {
			if v.State != StateDone {
				t.Errorf("%s: %s (%v), want done", v.Key, v.State, v.Error)
			}
		}
		if objs.closes != 1 {
			t.Errorf("closed the storage %d times, want 1", objs.closes)
		}
	})
}

// A folder of nothing but its marker is downloaded as an empty folder.
func TestDownloadFolderEmpty(t *testing.T) {
	folder := t.TempDir()
	objs := newMemObjects("empty/")
	m := NewManager(nil)
	res, err := m.DownloadFolder(t.Context(), DownloadFolderRequest{
		Prefix: "empty/", Folder: folder, Open: opener(objs), List: listSorted,
	})
	if err != nil || len(res.Items) != 0 {
		t.Fatalf("DownloadFolder() = %+v, %v; want no items", res, err)
	}
	if st, err := os.Stat(filepath.Join(folder, "empty")); err != nil || !st.IsDir() {
		t.Errorf("empty: %v, want made", err)
	}
	if objs.closes != 1 {
		t.Errorf("closed the storage %d times, want 1", objs.closes)
	}
}

// What has nothing to download is refused, and no folder is made for it.
func TestDownloadFolderRefusals(t *testing.T) {
	listErr := rpc.Errorf(rpc.KindConflict, "a linked folder")
	tests := []struct {
		name       string
		giveKeys   []string
		giveErr    error
		wantKind   string
		wantDetail string
	}{
		{name: "missing", giveKeys: []string{"other/a"}, wantKind: rpc.KindNotFound},
		{name: "all skipped", giveKeys: []string{"p//a"}, wantKind: rpc.KindValidation,
			wantDetail: DetailNothingToDownload},
		{name: "listing fails", giveKeys: []string{"p/a"}, giveErr: listErr, wantKind: rpc.KindConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			folder := t.TempDir()
			objs := newMemObjects(tt.giveKeys...)
			objs.listErr = tt.giveErr
			_, err := NewManager(nil).DownloadFolder(t.Context(), DownloadFolderRequest{
				Prefix: "p/", Folder: folder, Open: opener(objs), List: listSorted,
			})
			e := rpc.AsError(err)
			if e.Kind() != tt.wantKind || e.Data.Detail != tt.wantDetail {
				t.Errorf("DownloadFolder() = %v (detail %q), want %s (detail %q)",
					err, e.Data.Detail, tt.wantKind, tt.wantDetail)
			}
			if tt.giveErr != nil && !errors.Is(err, tt.giveErr) {
				t.Errorf("DownloadFolder() = %v, want the listing's error", err)
			}
			if entries, _ := os.ReadDir(folder); len(entries) != 0 {
				t.Errorf("made %v in the folder, want nothing", entries)
			}
			if objs.closes != 1 {
				t.Errorf("closed the storage %d times, want 1", objs.closes)
			}
		})
	}
}

// Two folder downloads of one folder at once get different folders.
func TestDownloadFolderTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folder := t.TempDir()
		m := NewManager(nil)
		var roots []string
		for range 2 {
			res, err := m.DownloadFolder(t.Context(), DownloadFolderRequest{
				Prefix: "p/", Folder: folder, Open: opener(newMemObjects("p/a")), List: listSorted,
			})
			if err != nil {
				t.Fatalf("DownloadFolder(): %v", err)
			}
			roots = append(roots, filepath.Base(res.LocalPath))
		}
		synctest.Wait()
		if diff := cmp.Diff([]string{"p", "p (1)"}, roots); diff != "" {
			t.Errorf("folders mismatch (-want +got):\n%s", diff)
		}
	})
}
