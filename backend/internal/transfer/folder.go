package transfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Why an object of a folder download was not downloaded (SkippedKey.Reason).
const (
	// SkipBadKey is a key with an empty, "." or ".." element: it names no
	// place inside the folder.
	SkipBadKey = "badKey"
	// SkipBadName is a key with an element the local system cannot store as
	// a file or folder name.
	SkipBadName = "badName"
	// SkipFileFolderClash is an object whose path is also a folder of the
	// download ("x" next to "x/y"): the folder is kept.
	SkipFileFolderClash = "fileFolderClash"
	// SkipCaseClash is a key that the local system, ignoring case, cannot
	// tell from an earlier one.
	SkipCaseClash = "caseClash"
)

// DetailNothingToDownload: everything under the folder was skipped.
const DetailNothingToDownload = "nothingToDownload"

func DownloadSkipReasons() []string {
	return []string{SkipBadKey, SkipBadName, SkipFileFolderClash, SkipCaseClash}
}

type SkippedKey struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// DownloadFolderRequest downloads every current object under the folder
// Prefix into a new local folder in Folder named after it ("photos",
// "photos (1)" when taken), recreating its subfolders, empty ones included.
type DownloadFolderRequest struct {
	ConnID string
	Bucket string
	Prefix string // a folder: not empty, ends in "/"
	Folder string
	// Open opens the storage of the folder; its Objects serves the listing
	// and every transfer, and is closed after the last.
	Open func(ctx context.Context) (source.Objects, error)
	// List calls page with every object under prefix, folders as keys
	// ending in "/" where the storage shows them.
	List func(ctx context.Context, objs source.Objects, prefix string, page func([]source.Object) error) error
	// Access, if set, decides how each object is read once its transfer
	// starts (nil: without a key).
	Access func(ctx context.Context, objs source.Objects, key string) (ObjectAccess, error)
}

// ObjectAccess is how one object of a folder download is read.
type ObjectAccess struct {
	Read source.ReadOptions
	// Found, if set, receives what the HEAD before the download has shown.
	Found func(info source.ObjectInfo)
	// Release, if set, is called once the object is downloaded or failed.
	Release func()
}

type FolderResult struct {
	// LocalPath is the folder made for the download.
	LocalPath        string         `json:"localPath"`
	Items            []View         `json:"items"`
	Skipped          []SkippedKey   `json:"skipped"`
	SkippedTruncated bool           `json:"skippedTruncated,omitempty"`
	SkippedCounts    map[string]int `json:"skippedCounts"`
}

func (m *Manager) DownloadFolder(ctx context.Context, r DownloadFolderRequest) (FolderResult, error) {
	folder, err := checkFolder(r.Folder)
	if err != nil {
		return FolderResult{}, err
	}
	name, err := folderName(runtime.GOOS, r.Prefix)
	if err != nil {
		return FolderResult{}, err
	}
	objs, err := r.Open(ctx)
	if err != nil {
		return FolderResult{}, err
	}
	var listed []source.Object
	err = r.List(ctx, objs, r.Prefix, func(page []source.Object) error {
		listed = append(listed, page...)
		return nil
	})
	if err != nil {
		_ = objs.Close()
		return FolderResult{}, err
	}
	if len(listed) == 0 {
		_ = objs.Close()
		return FolderResult{}, rpc.Errorf(rpc.KindNotFound, "folder %s not found", r.Prefix)
	}
	tree := localTree(runtime.GOOS, r.Prefix, listed)
	if len(tree.files) == 0 && len(tree.dirs) == 0 && !tree.self {
		_ = objs.Close()
		return FolderResult{}, nothingToDownload(r.Prefix, tree.skipped)
	}
	root, err := m.makeRoot(folder, name)
	if err != nil {
		_ = objs.Close()
		return FolderResult{}, err
	}
	if err := makeDirs(root, tree.dirs); err != nil {
		_ = objs.Close()
		return FolderResult{}, rpc.Errorf(rpc.KindInternal, "create folders in %s: %v", root, err)
	}
	s := share(objs, len(tree.files))
	res := FolderResult{LocalPath: root, Items: make([]View, 0, len(tree.files))}
	res.Skipped, res.SkippedTruncated, res.SkippedCounts = reportSkippedKeys(tree.skipped)
	for _, f := range tree.files {
		dst := filepath.Join(root, filepath.FromSlash(f.rel))
		j := m.add(View{
			Kind:      KindDownload,
			ConnID:    r.ConnID,
			Bucket:    r.Bucket,
			Key:       f.key,
			LocalPath: dst,
			Total:     f.size,
		}, s.release)
		m.mu.Lock()
		m.reserved[dst] = j.v.ID
		m.mu.Unlock()
		m.start(j, func(ctx context.Context) error { return fetchObject(ctx, s.objs, r.Access, j) })
		res.Items = append(res.Items, j.view())
	}
	return res, nil
}

// checkFolder returns the cleaned destination folder of a download.
func checkFolder(folder string) (string, error) {
	if !filepath.IsAbs(folder) {
		return "", rpc.InvalidParamsf("folder must be absolute")
	}
	if st, err := os.Stat(folder); err != nil || !st.IsDir() {
		return "", rpc.Errorf(rpc.KindNotFound, "destination folder %s does not exist", folder)
	}
	return filepath.Clean(folder), nil
}

// folderName is the local name of the folder prefix on goos: its last
// element.
func folderName(goos, prefix string) (string, error) {
	if !strings.HasSuffix(prefix, "/") || strings.Trim(prefix, "/") == "" {
		return "", rpc.InvalidParamsf("prefix %q names no folder", prefix)
	}
	name := path.Base(strings.TrimSuffix(prefix, "/"))
	if !validLocalName(goos, name) {
		return "", rpc.InvalidParamsf("the last element of prefix %q is not a folder name %s can store", prefix, goos)
	}
	return name, nil
}

// makeRoot creates the folder of a download under a free name: a new one,
// so that nothing of the download lands among files already on disk.
func (m *Manager) makeRoot(folder, name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for {
		candidate, err := freeName(name, func(candidate string) bool {
			p := filepath.Join(folder, candidate)
			if _, busy := m.reserved[p]; busy {
				return true
			}
			_, err := os.Lstat(p)
			return err == nil || !errors.Is(err, fs.ErrNotExist)
		})
		if err != nil {
			return "", err
		}
		root := filepath.Join(folder, candidate)
		err = os.Mkdir(root, 0o755)
		if err == nil {
			return root, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", rpc.Errorf(rpc.KindInternal, "create folder %s: %v", root, err)
		}
		// Made by someone else since the check: the next name.
	}
}

// makeDirs creates the folders of the tree (slash-separated, relative to
// root). On a failure it removes what it made, root included, as long as
// it is still empty.
func makeDirs(root string, dirs []string) error {
	var err error
	for _, d := range dirs {
		if err = os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			break
		}
	}
	if err == nil {
		return nil
	}
	for _, d := range slices.Backward(dirs) {
		_ = os.Remove(filepath.Join(root, filepath.FromSlash(d)))
	}
	_ = os.Remove(root)
	return err
}

// fetchObject downloads the object of j as access tells, after a HEAD: the
// object may have changed since it was listed.
func fetchObject(
	ctx context.Context, objs source.Objects,
	access func(ctx context.Context, objs source.Objects, key string) (ObjectAccess, error), j *job,
) error {
	ref := source.ObjectRef{Key: j.view().Key}
	var a ObjectAccess
	if access != nil {
		var err error
		if a, err = access(ctx, objs, ref.Key); err != nil {
			return err
		}
	}
	if a.Release != nil {
		defer a.Release()
	}
	info, err := objs.Head(ctx, ref, a.Read)
	if err != nil {
		return err
	}
	if a.Found != nil {
		a.Found(info)
	}
	j.mu.Lock()
	j.v.Total = info.Size
	j.mu.Unlock()
	return download(ctx, objs, ref, a.Read, j)
}

type treeFile struct {
	key  string
	rel  string // slash-separated, relative to the folder
	size int64
}

type tree struct {
	files []treeFile
	// dirs are the folders to make, parents first.
	dirs    []string
	skipped []SkippedKey
	// self tells that the folder itself was listed (its marker).
	self bool
}

// localTree places the objects listed under prefix into a local tree on
// goos. What cannot be placed is skipped with a reason; on systems that
// ignore case, the first key in listing order keeps a name.
func localTree(goos, prefix string, objs []source.Object) tree {
	var (
		t       tree
		entries []treeFile
		isDir   []bool
	)
	foldCase := goos == "darwin" || goos == "windows"
	spelled := make(map[string]string) // folded path → the path that took it
	for _, o := range objs {
		rest, ok := strings.CutPrefix(o.Key, prefix)
		if !ok {
			continue
		}
		if rest == "" {
			t.self = true
			continue
		}
		dir := strings.HasSuffix(rest, "/")
		rel := strings.TrimSuffix(rest, "/")
		if reason := elementsProblem(goos, rel); reason != "" {
			t.skipped = append(t.skipped, SkippedKey{Key: o.Key, Reason: reason})
			continue
		}
		if foldCase && caseTaken(spelled, rel) {
			t.skipped = append(t.skipped, SkippedKey{Key: o.Key, Reason: SkipCaseClash})
			continue
		}
		entries = append(entries, treeFile{key: o.Key, rel: rel, size: o.Size})
		isDir = append(isDir, dir)
	}
	dirs := make(map[string]bool)
	for i, e := range entries {
		if isDir[i] {
			dirs[e.rel] = true
		}
		for p := path.Dir(e.rel); p != "."; p = path.Dir(p) {
			dirs[p] = true
		}
	}
	for i, e := range entries {
		switch {
		case isDir[i]:
		case dirs[e.rel]:
			t.skipped = append(t.skipped, SkippedKey{Key: e.key, Reason: SkipFileFolderClash})
		default:
			t.files = append(t.files, e)
		}
	}
	// Sorted, a parent comes before its children.
	t.dirs = slices.Sorted(func(yield func(string) bool) {
		for d := range dirs {
			if !yield(d) {
				return
			}
		}
	})
	return t
}

// elementsProblem is why rel, a slash-separated path, cannot be placed on
// goos ("" if it can).
func elementsProblem(goos, rel string) string {
	elems := strings.Split(rel, "/")
	for _, e := range elems {
		if e == "" || e == "." || e == ".." {
			return SkipBadKey
		}
	}
	for _, e := range elems {
		if !validLocalName(goos, e) {
			return SkipBadName
		}
	}
	return ""
}

// caseTaken tells whether rel or a folder above it differs only in case
// from a path placed before; if not, it records rel and its folders.
func caseTaken(spelled map[string]string, rel string) bool {
	var paths []string
	for p := rel; p != "."; p = path.Dir(p) {
		paths = append(paths, p)
	}
	for _, p := range paths {
		if s, ok := spelled[strings.ToLower(p)]; ok && s != p {
			return true
		}
	}
	for _, p := range paths {
		spelled[strings.ToLower(p)] = p
	}
	return false
}

func nothingToDownload(prefix string, skipped []SkippedKey) error {
	_, _, counts := reportSkippedKeys(skipped)
	params := make(map[string]any, len(counts))
	var parts []string
	for _, reason := range DownloadSkipReasons() {
		if n := counts[reason]; n > 0 {
			params[reason] = n
			parts = append(parts, fmt.Sprintf("%d %s", n, reason))
		}
	}
	return rpc.Problemf("prefix", DetailNothingToDownload, "%s has nothing to download (skipped: %s)",
		prefix, strings.Join(parts, ", ")).WithParams(params)
}

// reportSkippedKeys caps the skipped objects of a result as reportSkipped
// does for uploads.
func reportSkippedKeys(skipped []SkippedKey) ([]SkippedKey, bool, map[string]int) {
	return reportSorted(skipped, func(s SkippedKey) (string, string) { return s.Key, s.Reason })
}
