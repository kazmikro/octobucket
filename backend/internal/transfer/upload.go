package transfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

// UploadRequest uploads a local file, or every regular file under a local
// directory, into the folder Prefix: a file keeps its name (Prefix + name), a
// directory its name and tree (Prefix + name + "/" + relative path).
type UploadRequest struct {
	ConnID    string
	Bucket    string
	Prefix    string // "" or a folder; a missing trailing "/" is added
	LocalPath string
	// Open opens the storage the files go to once the request is checked.
	// Its Objects serves the request and every transfer of it, several at a
	// time and for as long as they run; it is closed after the last.
	Open func(ctx context.Context) (source.Objects, error)
	// Addressing is that of the connection. With paths, the keys are paths
	// (each is checked and cleaned), a folder that does not exist holds
	// nothing, and a refusal to look for existing files refuses the upload.
	Addressing source.Addressing
	// Write is how the objects are written (a customer key, if any); the
	// content type and time are each file's.
	Write source.WriteOptions
	// Uploaded, if set, is called after each object is stored.
	Uploaded func(key string, w source.Written)
	// Hold, if set, is taken for each queued transfer and released once it
	// has ended (holdFor).
	Hold func() (release func())
	// OnConflict decides what happens to files whose key already exists
	// (a conflict policy; "" is conflict.Ask).
	OnConflict string
}

type UploadResult struct {
	Items []View `json:"items"`
	// Conflicts lists existing keys the request would overwrite (asked or
	// skipped; with "replace", the ones overwritten), sorted and capped at
	// conflict.MaxReported.
	Conflicts          []string `json:"conflicts"`
	ConflictsTruncated bool     `json:"conflictsTruncated,omitempty"`
	RequiresReplace    bool     `json:"requiresReplace,omitempty"`
	// Skipped lists local entries not uploaded and why, sorted and capped
	// as Conflicts; SkippedCounts counts them all by reason.
	Skipped          []SkippedPath  `json:"skipped"`
	SkippedTruncated bool           `json:"skippedTruncated,omitempty"`
	SkippedCounts    map[string]int `json:"skippedCounts"`
}

type uploadPlan struct {
	request         UploadRequest
	objs            source.Objects
	items           []item
	existing        []string
	requiresReplace bool
	skipped         []SkippedPath
}

func (m *Manager) Upload(ctx context.Context, r UploadRequest) (UploadResult, error) {
	policy, err := conflict.ParsePolicy(r.OnConflict)
	if err != nil {
		return UploadResult{}, err
	}
	plan, err := prepareUpload(ctx, r, policy)
	if err != nil {
		return UploadResult{}, err
	}
	res := m.queueUpload(plan, policy)
	var skipped []SkippedPath
	if !plan.held(policy) {
		skipped = plan.skipped
	}
	res.Skipped, res.SkippedTruncated, res.SkippedCounts = reportSkipped(skipped)
	return res, nil
}

func prepareUpload(ctx context.Context, r UploadRequest, policy conflict.Policy) (*uploadPlan, error) {
	if !filepath.IsAbs(r.LocalPath) {
		return nil, rpc.InvalidParamsf("localPath must be absolute")
	}
	r.LocalPath = filepath.Clean(r.LocalPath)
	if _, err := localName(r.LocalPath); err != nil {
		return nil, err
	}
	st, err := os.Stat(r.LocalPath)
	if err != nil {
		return nil, fileError(err)
	}
	objs, err := r.Open(ctx)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = objs.Close()
		}
	}()
	if err := source.CheckWrites(ctx, objs); err != nil {
		return nil, err
	}
	paths := r.Addressing == source.AddressingPaths
	v, _ := objs.(source.KeyValidator)
	items, skipped, err := collectUploads(ctx, r, st, v)
	if err != nil {
		return nil, err
	}
	if paths {
		if err := cleanPaths(items, v); err != nil {
			return nil, err
		}
	}
	existing, err := existingKeys(ctx, objs, r, st.IsDir(), items, paths, policy)
	if err != nil {
		return nil, err
	}
	r.Write.IfAbsent = policy != conflict.Replace
	plan := &uploadPlan{request: r, objs: objs, items: items, existing: existing, skipped: skipped}
	if checker, ok := objs.(source.ExclusiveWriteChecker); ok && r.Write.IfAbsent {
		if err := checkExclusiveWrites(ctx, checker, items, existing); err != nil {
			kind := rpc.AsError(err).Kind()
			if policy != conflict.Ask || kind != rpc.KindNotImplemented && kind != rpc.KindAccessDenied {
				return nil, err
			}
			plan.requiresReplace = true
		}
	}
	keep = true
	return plan, nil
}

func checkExclusiveWrites(ctx context.Context, checker source.ExclusiveWriteChecker, items []item, existing []string) error {
	checked := make(map[int64]bool)
	for _, it := range items {
		if _, found := slices.BinarySearch(existing, it.key); found || checked[it.info.Size()] {
			continue
		}
		if err := checker.CheckUploadIfAbsent(ctx, it.info.Size()); err != nil {
			return err
		}
		checked[it.info.Size()] = true
	}
	return nil
}

func (m *Manager) queueUpload(p *uploadPlan, policy conflict.Policy) UploadResult {
	res := UploadResult{Items: []View{}, RequiresReplace: p.requiresReplace}
	res.Conflicts, res.ConflictsTruncated = conflict.Report(p.existing)
	items := filterByPolicy(p.items, p.existing, policy)
	if p.requiresReplace {
		items = nil
	}
	s := share(p.objs, len(items))
	p.objs = nil // the transfers now own the storage
	r := p.request
	for _, it := range items {
		j := m.add(View{
			Kind:      KindUpload,
			ConnID:    r.ConnID,
			Bucket:    r.Bucket,
			Key:       it.key,
			LocalPath: it.path,
			Total:     it.info.Size(),
		}, holdFor(r.Hold, s.release))
		m.start(j, func(ctx context.Context) error {
			return upload(ctx, s.objs, r, it, j)
		})
		res.Items = append(res.Items, j.view())
	}
	return res
}

type item struct {
	path string
	key  string
	// info is of the file when it was listed: the one upload sends.
	info fs.FileInfo
}

// localName is the name a local file or directory keeps in the storage.
func localName(p string) (string, error) {
	name := filepath.Base(p)
	if name == "." || name == string(filepath.Separator) {
		return "", rpc.InvalidParamsf("localPath %q has no name to upload under", p)
	}
	return name, nil
}

// uploadKey is the key of a file or directory uploaded into the folder prefix.
func uploadKey(prefix, localPath string) string {
	name, _ := localName(localPath)
	return dirPrefix(prefix) + name
}

// collectUploads lists the files to upload and the entries it skips; v, if
// not nil, checks the key of a single file (a folder's keys are left to the
// storage). st is of the path the user named, a symbolic link followed: it
// is uploaded under the link's name. Links inside a folder are not followed.
// No file to upload refuses the path (a nothingError).
func collectUploads(
	ctx context.Context, r UploadRequest, st fs.FileInfo, v source.KeyValidator,
) ([]item, []SkippedPath, error) {
	key := uploadKey(r.Prefix, r.LocalPath)
	if !st.IsDir() {
		if !st.Mode().IsRegular() {
			skipped := []SkippedPath{{LocalPath: r.LocalPath, Reason: SkipSpecial}}
			return nil, skipped, nothingToUpload(r.LocalPath, skipped)
		}
		if v != nil {
			if err := v.ValidateKey(key); err != nil {
				return nil, nil, err
			}
		}
		if !pinFileID(st) {
			return nil, nil, rpc.Errorf(rpc.KindInternal, "cannot identify %s", r.LocalPath)
		}
		return []item{{path: r.LocalPath, key: key, info: st}}, nil, nil
	}
	root, err := walkRoot(r.LocalPath)
	if err != nil {
		return nil, nil, err
	}
	var (
		items   []item
		skipped []SkippedPath
		prefix  = dirPrefix(key)
		// Folders seen with nothing in them so far.
		empty = make(map[string]bool)
	)
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		local := filepath.Join(r.LocalPath, rel)
		if p != root {
			delete(empty, filepath.Dir(local))
		}
		switch {
		case d.IsDir():
			empty[local] = true
			return nil
		case !d.Type().IsRegular():
			skipped = append(skipped, SkippedPath{LocalPath: local, Reason: skipReason(d.Type())})
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !pinFileID(info) {
			return fmt.Errorf("cannot identify %s", p)
		}
		items = append(items, item{
			path: local,
			key:  prefix + filepath.ToSlash(rel),
			info: info,
		})
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, rpc.Errorf(rpc.KindInternal, "cannot read %s: %v", r.LocalPath, err)
	}
	for dir := range empty {
		skipped = append(skipped, SkippedPath{LocalPath: dir, Reason: SkipEmptyFolder})
	}
	if len(items) == 0 {
		return nil, skipped, nothingToUpload(r.LocalPath, skipped)
	}
	sort.Slice(items, func(a, b int) bool { return items[a].key < items[b].key })
	return items, skipped, nil
}

// pinFileID makes info hold the identity of the file it describes now, as
// upload's os.SameFile needs. On Windows a FileInfo got by path (os.Stat,
// DirEntry.Info on file systems without file ids in listings) reads the id by
// that path at its first os.SameFile: first done in upload, after os.Open, it
// would be of a file renamed over the listed one since. Elsewhere the id is
// already in info and this costs nothing. False: the file cannot be
// identified now (on Windows, it cannot be opened).
func pinFileID(info fs.FileInfo) bool {
	return os.SameFile(info, info)
}

// walkRoot is the folder to walk for the folder the user named: WalkDir does
// not descend into a root that is a symbolic link.
func walkRoot(path string) (string, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return "", fileError(err)
	}
	if st.Mode()&fs.ModeSymlink == 0 {
		return path, nil
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fileError(err)
	}
	return root, nil
}

// cleanPaths checks every key as a path (v is the storage's own check) and
// gives each its clean form: the key the file is stored and found under.
func cleanPaths(items []item, v source.KeyValidator) error {
	for i := range items {
		if v != nil {
			if err := v.ValidateKey(items[i].key); err != nil {
				return err
			}
		}
		items[i].key, _ = source.CleanPath(items[i].key)
	}
	return nil
}

// existingKeys returns the sorted keys of items that exist already. With
// paths, a folder at the key of a file counts and a missing folder has
// nothing in it. A refused lookup is allowed only for explicit replace.
func existingKeys(
	ctx context.Context, objs source.Objects, r UploadRequest, dir bool, items []item, paths bool, policy conflict.Policy,
) ([]string, error) {
	var (
		existing []string
		err      error
	)
	if dir {
		keys := make(map[string]bool, len(items))
		for _, it := range items {
			keys[it.key] = true
		}
		existing, err = existingUnder(ctx, objs, dirPrefix(uploadKey(r.Prefix, r.LocalPath)), keys)
	} else {
		var ok bool
		if ok, err = storage.Exists(ctx, objs, items[0].key); ok {
			existing = []string{items[0].key}
		}
	}
	if err == nil {
		return existing, nil
	}
	switch kind := rpc.AsError(err).Kind(); {
	case paths && dir && kind == rpc.KindNotFound:
		return nil, nil
	case !paths && policy == conflict.Replace && kind == rpc.KindAccessDenied:
		err = nil // write-only credentials cannot check; upload as before
	}
	return existing, err
}

// existingUnder returns which of keys (all under prefix) exist as objects,
// sorted, by listing prefix once.
func existingUnder(ctx context.Context, objs source.Objects, prefix string, keys map[string]bool) ([]string, error) {
	var out []string
	req := source.ListRequest{Prefix: prefix, Recursive: true}
	for {
		page, err := objs.List(ctx, req)
		if err != nil {
			return nil, err
		}
		for _, o := range page.Objects {
			if keys[o.Key] {
				out = append(out, o.Key)
			}
		}
		if page.NextToken == "" {
			break
		}
		req.Token = page.NextToken
	}
	slices.Sort(out)
	return out, nil
}

func filterByPolicy(items []item, existing []string, policy conflict.Policy) []item {
	switch {
	case len(existing) > 0 && policy == conflict.Ask:
		return nil
	case len(existing) > 0 && policy == conflict.Skip:
		items = slices.DeleteFunc(items, func(it item) bool {
			_, found := slices.BinarySearch(existing, it.key)
			return found
		})
	}
	return items
}

// fileError reports a local file error; only a missing file is not_found.
func fileError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return rpc.Errorf(rpc.KindNotFound, "%v", err)
	}
	return rpc.Errorf(rpc.KindInternal, "%v", err)
}

func dirPrefix(key string) string {
	if key != "" && !strings.HasSuffix(key, "/") {
		key += "/"
	}
	return key
}

// upload sends the file it was listed as, or nothing: os.Open follows links
// anywhere in the path, so a file or a folder above it replaced since (by a
// link out of the folder, or a new file renamed over it) is refused.
func upload(ctx context.Context, objs source.Objects, r UploadRequest, it item, j *job) error {
	f, err := os.Open(it.path)
	if err != nil {
		return fileError(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fileError(err)
	}
	if !st.Mode().IsRegular() || !os.SameFile(st, it.info) {
		return localFileChanged(it.path)
	}
	o := r.Write
	o.ContentType = mime.TypeByExtension(filepath.Ext(it.path))
	o.ModTime = st.ModTime()
	w, err := objs.Upload(ctx, it.key, f, st.Size(), j, o)
	if err == nil && r.Uploaded != nil {
		r.Uploaded(it.key, w)
	}
	return err
}
