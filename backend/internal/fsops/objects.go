package fsops

import (
	"context"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

var (
	_ source.Objects      = (*objects)(nil)
	_ source.KeyValidator = (*objects)(nil)
	_ source.Exister      = (*objects)(nil)
	_ source.ObjectCopier = (*objects)(nil)
	_ source.Mover        = (*objects)(nil)

	_ source.CopiedSourceRemover = (*objects)(nil)
	_ CopyView                   = (*objects)(nil)
)

// CopyView lists the full source tree, including its explicit directories.
// A missing directory yields an empty page.
type CopyView interface {
	ListTree(ctx context.Context, prefix string, page func([]source.Object) error) error
}

// NewObjects is the storage of files that open reaches, as the core sees
// storages: paths are keys, folders are prefixes ending in "/", a listing
// is one page and there are no buckets, versions or customer keys. Every
// call opens its own Files and closes it, so the Objects is safe for
// concurrent use.
//
// List, Head, CreateFolder, Delete and Exists report errors as RPCError
// does; uploads, downloads, copies and moves also classify the network and
// TLS errors of the protocol (see DataError).
func NewObjects(open func(ctx context.Context) (source.Files, error)) source.Objects {
	return &objects{open: open}
}

// ObjectsOn is NewObjects on a Files already opened: for the calls of one
// request, which open the connection only once. A Files takes no concurrent
// calls, so the calls take turns on f; Close closes f.
func ObjectsOn(f source.Files) source.Objects {
	return &objects{opened: f}
}

type objects struct {
	open func(ctx context.Context) (source.Files, error)
	// opened, when not nil, is the one Files every call works on.
	opened source.Files
	mu     sync.Mutex
}

func (o *objects) with(ctx context.Context, fn func(f source.Files) error) error {
	if o.opened != nil {
		o.mu.Lock()
		defer o.mu.Unlock()
		return fn(o.opened)
	}
	f, err := o.open(ctx)
	if err != nil {
		return err
	}
	defer f.Close()
	return fn(f)
}

// FolderPath is the path of a folder given as a prefix ("a/b/" or "").
func FolderPath(prefix string) (string, error) {
	p, err := source.CleanPath(prefix)
	if err != nil {
		return "", rpc.InvalidParamsf("%v", err)
	}
	return p, nil
}

func folderPrefix(p string) string {
	if p == "" {
		return ""
	}
	return p + "/"
}

func fileObject(e source.Entry) source.Object {
	return source.Object{Key: e.Path, Size: e.Size, LastModified: e.ModTime}
}

func noKeys(keys ...*source.CustomerKey) error {
	for _, k := range keys {
		if k != nil {
			return rpc.InvalidParamsf("the connection has no encryption keys")
		}
	}
	return nil
}

// List lists a folder in one page: folders as prefixes, files as objects;
// recursively, every file under it. A prefix that does not end in "/" is a
// folder and the start of a name in it, as keys begin with it: only the
// entries of that folder whose name begins so, and a missing folder holds
// none. Token and PageSize do not apply.
func (o *objects) List(ctx context.Context, r source.ListRequest) (source.ObjectPage, error) {
	prefix := r.Prefix
	cut := strings.LastIndex(prefix, "/") + 1
	start := prefix[cut:]
	dir, err := FolderPath(prefix[:cut])
	if err != nil {
		return source.ObjectPage{}, err
	}
	page := source.ObjectPage{Prefixes: []string{}, Objects: []source.Object{}}
	err = o.with(ctx, func(f source.Files) error {
		list := f.List
		if r.Recursive {
			list = func(ctx context.Context, dir string) ([]source.Entry, error) {
				return ListDescent(ctx, f, dir)
			}
		}
		entries, err := list(ctx, dir)
		if err != nil && start != "" && !isFolder(ctx, f, dir) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, e := range entries {
			switch {
			case !strings.HasPrefix(e.Name(), start):
			case !e.IsDir:
				page.Objects = append(page.Objects, fileObject(e))
			case !r.Recursive:
				page.Prefixes = append(page.Prefixes, folderPrefix(e.Path))
			default:
				err := Walk(ctx, f, e.Path, func(e source.Entry) error {
					if !e.IsDir {
						page.Objects = append(page.Objects, fileObject(e))
					}
					return nil
				})
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return page, RPCError(err)
	}
	// Servers list in an order of their own; the listing of a key store is
	// by key, and the browser counts on that.
	slices.Sort(page.Prefixes)
	slices.SortFunc(page.Objects, func(a, b source.Object) int { return strings.Compare(a.Key, b.Key) })
	return page, nil
}

// isFolder tells whether a folder is at dir; what cannot be told counts as
// one, so that its error stands.
func isFolder(ctx context.Context, f source.Files, dir string) bool {
	e, err := f.Stat(ctx, dir)
	if errors.Is(err, source.ErrNotFound) {
		return false
	}
	return err != nil || e.IsDir
}

func (o *objects) ListTree(ctx context.Context, prefix string, page func([]source.Object) error) error {
	dir, err := FolderPath(prefix)
	if err != nil {
		return err
	}
	var files []source.Object
	err = o.with(ctx, func(f source.Files) error {
		exists, err := Exists(ctx, f, dir)
		if err != nil || !exists {
			return err
		}
		if dir != "" {
			files = append(files, source.Object{Key: dir + "/"})
		}
		return Walk(ctx, f, dir, func(e source.Entry) error {
			if e.IsDir {
				files = append(files, source.Object{Key: e.Path + "/"})
			} else {
				files = append(files, fileObject(e))
			}
			return nil
		})
	})
	if err != nil {
		return RPCError(err)
	}
	return page(files)
}

// Head is the file at ref.Key; a folder is not found. A file has one
// version only: ref.VersionID does not apply.
func (o *objects) Head(ctx context.Context, ref source.ObjectRef, ro source.ReadOptions) (source.ObjectInfo, error) {
	if err := noKeys(ro.CustomerKey); err != nil {
		return source.ObjectInfo{}, err
	}
	var info source.ObjectInfo
	err := o.with(ctx, func(f source.Files) error {
		e, err := f.Stat(ctx, ref.Key)
		if err != nil {
			return err
		}
		if e.IsDir {
			return rpc.Errorf(rpc.KindNotFound, "%s is a folder", ref.Key)
		}
		info = source.ObjectInfo{Key: e.Path, Size: e.Size, LastModified: e.ModTime,
			Metadata: map[string]string{}}
		return nil
	})
	return info, RPCError(err)
}

func (o *objects) CreateFolder(
	ctx context.Context, prefix string, wo source.WriteOptions,
) (string, source.Written, error) {
	if err := noKeys(wo.CustomerKey); err != nil {
		return "", source.Written{}, err
	}
	dir, err := FolderPath(prefix)
	if err != nil {
		return "", source.Written{}, err
	}
	if dir == "" {
		return "", source.Written{}, rpc.InvalidParamsf("prefix is required")
	}
	err = o.with(ctx, func(f source.Files) error { return f.Mkdir(ctx, dir) })
	if err != nil {
		return "", source.Written{}, RPCError(err)
	}
	return folderPrefix(dir), source.Written{}, nil
}

// Delete deletes files and folders with everything in them, going on past
// the ones that fail; a missing file counts as deleted. On an error the
// result is what was done before it.
func (o *objects) Delete(
	ctx context.Context, keys, prefixes []string, progress func(done, total int),
) (source.DeleteResult, error) {
	res := source.DeleteResult{Errors: []source.DeleteFailure{}}
	if progress == nil {
		progress = func(int, int) {}
	}
	for _, key := range keys {
		if err := o.ValidateKey(key); err != nil {
			return res, err
		}
	}
	dirs := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		dir, err := FolderPath(prefix)
		if err != nil || dir == "" {
			return res, rpc.InvalidParamsf("prefix %q is not a folder", prefix)
		}
		dirs = append(dirs, dir)
	}
	err := o.with(ctx, func(f source.Files) error {
		total := len(keys)
		// The count walks the tree the removal goes through: a folder in it
		// that may be a link fails it before anything of the tree is gone.
		linked := make(map[string]error, len(dirs))
		for _, dir := range dirs {
			if _, custom := f.(source.FolderRemover); custom {
				break
			}
			n, err := countFiles(ctx, f, dir)
			switch {
			case errors.Is(err, source.ErrLinkedFolder):
				linked[dir] = err
			case err == nil:
				total += n
			}
		}
		fail := func(key string, err error) {
			if _, ok := f.(source.FolderDeleteChecker); ok && errors.Is(err, source.ErrNotEmpty) {
				err = rpc.Errorf(rpc.KindConflict, "%v", err).WithDetail(source.ProblemFolderNotEmpty)
			}
			e := rpc.AsError(RPCError(err))
			failure := source.DeleteFailure{Key: key, Code: e.Kind(), Message: e.Message, Kind: e.Kind()}
			if e.Data != nil {
				failure.Detail = e.Data.Detail
			}
			res.Fail(failure)
		}
		for _, k := range keys {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := f.Remove(ctx, k); err != nil && !errors.Is(err, source.ErrNotFound) {
				fail(k, err)
				continue
			}
			res.Deleted++
			progress(res.Deleted, total)
		}
		for i, prefix := range prefixes {
			if err := linked[dirs[i]]; err != nil {
				fail(prefix, err)
				continue
			}
			dir := strings.TrimSuffix(prefix, "/")
			err := RemoveAll(ctx, f, dir, func(source.Entry) {
				res.Deleted++
				progress(res.Deleted, total)
			})
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				fail(prefix, err)
			}
		}
		return nil
	})
	return res, RPCError(err)
}

// CheckDeleteFolder is why Delete would not delete the folder prefix (a
// problem code, "" if it would).
func (o *objects) CheckDeleteFolder(ctx context.Context, prefix string) (string, error) {
	dir, err := FolderPath(prefix)
	if err != nil || dir == "" {
		return "", rpc.InvalidParamsf("prefix %q is not a folder", prefix)
	}
	var reason string
	err = o.with(ctx, func(f source.Files) error {
		c, ok := f.(source.FolderDeleteChecker)
		if !ok {
			return nil
		}
		err := c.CheckRemoveFolder(ctx, dir)
		if errors.Is(err, source.ErrNotEmpty) {
			reason, err = source.ProblemFolderNotEmpty, nil
		}
		return err
	})
	return reason, RPCError(err)
}

func countFiles(ctx context.Context, f source.Files, dir string) (int, error) {
	n := 0
	err := Walk(ctx, f, dir, func(e source.Entry) error {
		if !e.IsDir {
			n++
		}
		return nil
	})
	return n, err
}

func (o *objects) CheckUploadIfAbsent(ctx context.Context, size int64) error {
	return DataError(o.with(ctx, func(f source.Files) error {
		if _, ok := f.(source.ExclusiveWriter); !ok {
			return exclusiveWriteUnsupported()
		}
		if check, ok := f.(source.ExclusiveWriteChecker); ok {
			return check.CheckUploadIfAbsent(ctx, size)
		}
		return nil
	}))
}

func exclusiveWriteUnsupported() error {
	return rpc.Errorf(rpc.KindNotImplemented, "this storage cannot guarantee an upload without overwriting an existing file")
}

// Upload writes the file at key, creating its folder, and keeps
// wo.ModTime where the storage can. A canceled upload leaves key as it was:
// Write removes what it wrote.
func (o *objects) Upload(
	ctx context.Context, key string, src io.ReaderAt, size int64, m source.Meter, wo source.WriteOptions,
) (source.Written, error) {
	if err := noKeys(wo.CustomerKey); err != nil {
		return source.Written{}, err
	}
	if err := o.ValidateKey(key); err != nil {
		return source.Written{}, err
	}
	p, _ := source.CleanPath(key)
	err := o.with(ctx, func(f source.Files) error {
		write := f.Write
		if wo.IfAbsent {
			ew, ok := f.(source.ExclusiveWriter)
			if !ok {
				return exclusiveWriteUnsupported()
			}
			write = ew.WriteNew
		}
		if err := f.Mkdir(ctx, source.ParentPath(p)); err != nil {
			return err
		}
		r := &meteredReader{ctx: ctx, r: io.NewSectionReader(src, 0, size), m: m, remaining: size}
		if err := write(ctx, p, r); err != nil {
			// A file left under another name is told even to who canceled.
			var displaced *source.DisplacedError
			if ctx.Err() != nil && !errors.As(err, &displaced) {
				return ctx.Err()
			}
			return err
		}
		if ts, ok := f.(source.TimeSetter); ok && !wo.ModTime.IsZero() {
			// Keeping the time is a courtesy (sync jobs compare it); a server
			// that cannot does not fail the upload.
			_ = ts.SetModTime(ctx, p, wo.ModTime)
		}
		return nil
	})
	return source.Written{}, DataError(err)
}

// meteredReader counts what an upload has read for sending, and paces it.
type meteredReader struct {
	remaining int64
	ctx       context.Context
	r         io.Reader
	m         source.Meter
}

func (s *meteredReader) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := s.r.Read(p)
	s.remaining -= int64(n)
	if err == io.EOF && s.remaining != 0 {
		err = io.ErrUnexpectedEOF
	}
	if n > 0 && s.m != nil {
		if merr := s.m.Sent(s.ctx, n); merr != nil {
			return n, merr
		}
	}
	return n, err
}

// Download writes the file into w from the start and returns its time.
func (o *objects) Download(
	ctx context.Context, ref source.ObjectRef, w io.WriterAt, ro source.ReadOptions,
) (source.Downloaded, error) {
	if err := noKeys(ro.CustomerKey); err != nil {
		return source.Downloaded{}, err
	}
	var d source.Downloaded
	err := o.with(ctx, func(f source.Files) error {
		e, err := f.Stat(ctx, ref.Key)
		if err != nil {
			return err
		}
		if e.IsDir {
			return rpc.Errorf(rpc.KindNotFound, "%s is a folder", ref.Key)
		}
		in, err := f.Open(ctx, ref.Key, 0)
		if err != nil {
			return err
		}
		defer in.Close()
		if _, err := io.Copy(io.NewOffsetWriter(w, 0), in); err != nil {
			return err
		}
		if err := in.Close(); err != nil {
			return err
		}
		d.ModTime = e.ModTime
		return nil
	})
	return d, DataError(err)
}

func (o *objects) Close() error {
	if o.opened != nil {
		return o.opened.Close()
	}
	return nil
}

// ValidateKey takes every key that is a path of a file: no limit of its
// own, but not the root and nothing outside it.
func (*objects) ValidateKey(key string) error {
	p, err := source.CleanPath(key)
	if err != nil || p == "" {
		return rpc.InvalidParamsf("key %q is not a file path", p)
	}
	return nil
}

// Exists tells whether a file or folder is at key.
func (o *objects) Exists(ctx context.Context, key string) (bool, error) {
	var ok bool
	err := o.with(ctx, func(f source.Files) error {
		var err error
		ok, err = Exists(ctx, f, key)
		return err
	})
	return ok, RPCError(err)
}

// Copy copies through this computer where the storage has no copy of its
// own, keeping the modification time where it can.
func (o *objects) Copy(
	ctx context.Context, src source.ObjectRef, dstKey string, co source.CopyOptions,
) (source.Copied, error) {
	if err := noKeys(co.Read.CustomerKey, co.Write.CustomerKey); err != nil {
		return source.Copied{}, err
	}
	var out source.Copied
	err := o.with(ctx, func(f source.Files) error {
		e, err := f.Stat(ctx, src.Key)
		if err != nil {
			return err
		}
		if err := f.Mkdir(ctx, source.ParentPath(dstKey)); err != nil {
			return err
		}
		if err := copyObjectFile(ctx, f, e, dstKey, co.Write.IfAbsent); err != nil {
			return err
		}
		if ts, ok := f.(source.TimeSetter); ok && !e.ModTime.IsZero() {
			_ = ts.SetModTime(ctx, dstKey, e.ModTime)
		}
		out.Source = source.ObjectInfo{Key: e.Path, Size: e.Size, LastModified: e.ModTime}
		return nil
	})
	return out, DataError(err)
}

func copyObjectFile(ctx context.Context, f source.Files, e source.Entry, dst string, ifAbsent bool) error {
	write := f.Write
	if ifAbsent {
		w, ok := f.(source.ExclusiveWriter)
		if !ok {
			return rpc.Errorf(rpc.KindNotImplemented, "the provider cannot copy without risking replacement of a new destination")
		}
		write = w.WriteNew
	} else if sc, ok := f.(source.ServerCopier); ok {
		return sc.Copy(ctx, e.Path, dst)
	}
	r, err := f.Open(ctx, e.Path, 0)
	if err != nil {
		return err
	}
	defer r.Close()
	return write(ctx, dst, &sizedReader{Reader: r, remaining: e.Size})
}

// The writer receives EOF (and can publish its temporary file) only after
// the expected number of bytes and the source's final transfer status.
type sizedReader struct {
	io.Reader
	remaining int64
}

func (r *sizedReader) Read(buf []byte) (int, error) {
	n, err := r.Reader.Read(buf)
	r.remaining -= int64(n)
	if r.remaining < 0 || (err == io.EOF && r.remaining != 0) {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func (o *objects) Move(ctx context.Context, from, to string, ifAbsent bool) (int64, error) {
	var size int64
	err := o.with(ctx, func(f source.Files) error {
		e, err := f.Stat(ctx, from)
		if err != nil {
			return err
		}
		if e.IsDir {
			return rpc.Errorf(rpc.KindConflict, "the selected file is now a directory")
		}
		size = e.Size
		if err := f.Mkdir(ctx, source.ParentPath(to)); err != nil {
			return err
		}
		if ifAbsent {
			renamer, ok := f.(source.ExclusiveRenamer)
			if !ok {
				return rpc.Errorf(rpc.KindNotImplemented, "the provider cannot move without risking replacement of a new destination")
			}
			return renamer.RenameNew(ctx, from, to)
		}
		return moveOnto(ctx, f, from, to)
	})
	return size, DataError(err)
}

// moveOnto renames from to to, replacing what is there: the caller has
// decided to. A file at to is never removed before from has its name, as a
// rename that then fails would leave neither: the rename of the storage
// replaces it where it does that, else the file stands aside for from
// (source.Swap) and is put back when the rename fails.
func moveOnto(ctx context.Context, f source.Files, from, to string) error {
	e, err := f.Stat(ctx, to)
	switch {
	case errors.Is(err, source.ErrNotFound):
		return f.Rename(ctx, from, to)
	case err != nil:
		return err
	case e.IsDir:
		return rpc.Errorf(rpc.KindConflict, "the destination is a directory")
	}
	if guard, ok := f.(source.MoveReplacementGuard); ok {
		if err := guard.CheckMoveReplacement(ctx, from, to); err != nil {
			return err
		}
	}
	err = f.Rename(ctx, from, to)
	if err == nil || ctx.Err() != nil {
		return err
	}
	// A cancel does not cut the steps off: between them the file is under
	// another name.
	ops := func(ctx context.Context) source.SwapOps {
		return source.SwapOps{
			Rename: func(from, to string) error { return f.Rename(ctx, from, to) },
			Remove: func(p string) error { return f.Remove(ctx, p) },
			Exists: func(p string) (bool, error) { return Exists(ctx, f, p) },
		}
	}
	backup := source.JoinPath(source.ParentPath(to), source.BackupName(path.Base(to)))
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), swapTimeout)
	defer cancel()
	if err := source.Swap(ops(sctx), from, to, backup); err != nil {
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), swapTimeout)
		defer cancel()
		return source.PutBack(ops(bctx), to, backup, err)
	}
	return nil
}

// DeleteCopied removes the file a copy into another storage was made of,
// only while it is the file that was copied: it is first set aside under a
// hidden name (a rename on the server, so a writer that replaces it
// meanwhile keeps the name), compared there by size and modification time,
// and put back when it differs.
func (o *objects) DeleteCopied(ctx context.Context, info source.ObjectInfo) error {
	return DataError(o.with(ctx, func(f source.Files) error {
		aside := source.JoinPath(source.ParentPath(info.Key), source.BackupName(path.Base(info.Key)))
		if err := f.Rename(ctx, info.Key, aside); err != nil {
			return err
		}
		e, err := f.Stat(ctx, aside)
		if err == nil && !e.IsDir && e.Size == info.Size && e.ModTime.Equal(info.LastModified) {
			return f.Remove(ctx, aside)
		}
		exists, xerr := Exists(ctx, f, info.Key)
		if xerr != nil || exists {
			return rpc.Errorf(rpc.KindConflict,
				"%s changed after it was copied and a new file took its name; the copied one was kept as %s",
				info.Key, aside)
		}
		if perr := f.Rename(ctx, aside, info.Key); perr != nil {
			return rpc.Errorf(rpc.KindConflict, "%s changed after it was copied; it was kept as %s: %v",
				info.Key, aside, perr)
		}
		if err != nil {
			return err
		}
		return rpc.Errorf(rpc.KindConflict, "%s changed after it was copied; it was kept", info.Key)
	}))
}

// swapTimeout bounds replacing a file in steps, and putting it back.
const swapTimeout = 30 * time.Second

func (o *objects) RemoveEmptyFolders(ctx context.Context, prefixes []string) error {
	return DataError(o.with(ctx, func(f source.Files) error {
		var errs []error
		for _, p := range prefixes {
			dir, err := source.CleanPath(p)
			if err != nil {
				return err
			}
			if dir == "" {
				continue
			}
			rm, ok := f.(source.EmptyDirRemover)
			if !ok {
				return rpc.Errorf(rpc.KindNotImplemented, "the provider cannot safely remove an empty source directory")
			}
			errs = append(errs, rm.RemoveEmptyDir(ctx, dir))
		}
		return errors.Join(errs...)
	}))
}

func (o *objects) CheckMoveIfAbsent(ctx context.Context) error {
	return o.with(ctx, func(f source.Files) error {
		if _, ok := f.(source.ExclusiveRenamer); !ok {
			return rpc.Errorf(rpc.KindNotImplemented, "the server cannot atomically move into an unoccupied destination")
		}
		return nil
	})
}

func (o *objects) CheckCopyIfAbsent(ctx context.Context, size int64) error {
	return o.CheckUploadIfAbsent(ctx, size)
}
