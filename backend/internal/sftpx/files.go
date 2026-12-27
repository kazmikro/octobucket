package sftpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"octobucket/backend/internal/source"
)

var (
	_ source.Files         = (*files)(nil)
	_ source.TimeSetter    = (*files)(nil)
	_ source.DescentLister = (*files)(nil)
)

// files is source.Files over a pool of sessions: every call takes a session
// for its duration, and a reader of Open keeps its own until it is closed.
type files struct {
	pool *pool
	// base is the absolute folder on the server the root of the connection
	// is.
	base string
}

func (f *files) abs(p string) (string, error) {
	clean, err := source.CleanPath(p)
	if err != nil {
		return "", err
	}
	return path.Join(f.base, clean), nil
}

// do runs fn on a session; a session whose operation failed for any reason
// but a refusal of the server is not reused.
func (f *files) do(ctx context.Context, fn func(c *sftp.Client) error) error {
	s, err := f.pool.get(ctx)
	if err != nil {
		return err
	}
	err = s.run(ctx, fn)
	f.pool.put(s, healthy(err))
	return err
}

func (f *files) List(ctx context.Context, dir string) ([]source.Entry, error) {
	abs, err := f.abs(dir)
	if err != nil {
		return nil, err
	}
	var list []os.FileInfo
	err = f.do(ctx, func(c *sftp.Client) error {
		var err error
		list, err = c.ReadDirContext(ctx, abs)
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	clean, _ := source.CleanPath(dir)
	out := make([]source.Entry, 0, len(list))
	for _, fi := range list {
		if fi.Name() == "." || fi.Name() == ".." {
			continue
		}
		out = append(out, entry(source.JoinPath(clean, fi.Name()), fi))
	}
	return out, nil
}

// ListDescent refuses a dir reached through a link: READDIR follows them.
func (f *files) ListDescent(ctx context.Context, dir string) ([]source.Entry, error) {
	clean, err := source.CleanPath(dir)
	if err != nil {
		return nil, err
	}
	if clean != "" {
		abs, _ := f.abs(clean)
		err := f.do(ctx, func(c *sftp.Client) error {
			base, err := resolveDirectory(c, f.base)
			if err != nil {
				return err
			}
			resolved, err := resolveDirectory(c, abs)
			if err != nil {
				return err
			}
			if resolved != path.Join(base, clean) {
				return fmt.Errorf("%s leads to %s: %w", clean, resolved, source.ErrLinkedFolder)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return f.List(ctx, dir)
}

func (f *files) Stat(ctx context.Context, p string) (source.Entry, error) {
	abs, err := f.abs(p)
	if err != nil {
		return source.Entry{}, err
	}
	clean, _ := source.CleanPath(p)
	var out source.Entry
	err = f.do(ctx, func(c *sftp.Client) error {
		var err error
		out, err = stat(c, clean, abs)
		return err
	})
	return out, err
}

// stat follows symbolic links, as listings show what they point to.
func stat(c *sftp.Client, clean, abs string) (source.Entry, error) {
	fi, err := c.Stat(abs)
	if err != nil {
		return source.Entry{}, mapErr(err)
	}
	return entry(clean, fi), nil
}

func (f *files) Mkdir(ctx context.Context, p string) error {
	clean, err := source.CleanPath(p)
	if err != nil {
		return err
	}
	return f.do(ctx, func(c *sftp.Client) error {
		if clean != "" {
			if err := f.checkParents(c, clean); err != nil {
				return err
			}
		}
		var dir string
		for _, el := range strings.Split(clean, "/") {
			if el == "" {
				continue
			}
			dir = source.JoinPath(dir, el)
			abs := path.Join(f.base, dir)
			fi, err := c.Lstat(abs)
			switch {
			case err == nil && fi.IsDir():
				continue
			case err == nil:
				return fmt.Errorf("%s is a file: %w", dir, source.ErrExists)
			case !errors.Is(mapErr(err), source.ErrNotFound):
				return mapErr(err)
			}
			if err := c.Mkdir(abs); err != nil {
				// Another session may have made it meanwhile (copies run in
				// parallel and make the same folders).
				if fi, serr := c.Lstat(abs); serr == nil && fi.IsDir() {
					continue
				}
				return mapErr(err)
			}
		}
		return nil
	})
}

// SFTP v3 has no unlink relative to an open directory handle. Even a
// successful LSTAT immediately before descent would let a renamed ancestor
// redirect the next REMOVE. RMDIR itself cannot follow a final symlink or
// remove a nonempty folder.
func (f *files) RemoveFolder(ctx context.Context, dir string, emptyOnly bool, _ func(source.Entry)) error {
	clean, err := source.CleanPath(dir)
	if err != nil || clean == "" {
		return err
	}
	abs, err := f.abs(clean)
	if err != nil {
		return err
	}
	return f.do(ctx, func(c *sftp.Client) error {
		if err := f.checkParents(c, clean); err != nil {
			return err
		}
		fi, err := c.Lstat(abs)
		if errors.Is(mapErr(err), source.ErrNotFound) {
			return nil
		}
		if err != nil {
			return mapErr(err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is no longer a directory: %w", clean, source.ErrExists)
		}
		if err := c.RemoveDirectory(abs); err != nil {
			if errors.Is(mapErr(err), source.ErrNotFound) {
				return nil
			}
			if fi, serr := c.Lstat(abs); serr == nil && !fi.IsDir() {
				return fmt.Errorf("%s is no longer a directory: %w", clean, source.ErrExists)
			}
			if children, listErr := c.ReadDir(abs); listErr == nil && len(children) > 0 {
				if emptyOnly {
					return nil
				}
				return fmt.Errorf("%s: recursive deletion cannot safely follow a changing directory over SFTP: %w", clean, source.ErrNotEmpty)
			}
			return mapErr(err)
		}
		return nil
	})
}

// CheckRemoveFolder refuses a folder with entries, as RemoveFolder does.
func (f *files) CheckRemoveFolder(ctx context.Context, dir string) error {
	clean, err := source.CleanPath(dir)
	if err != nil || clean == "" {
		return err
	}
	abs, err := f.abs(clean)
	if err != nil {
		return err
	}
	return f.do(ctx, func(c *sftp.Client) error {
		children, err := c.ReadDir(abs)
		switch {
		case errors.Is(mapErr(err), source.ErrNotFound):
			return nil
		case err != nil:
			return mapErr(err)
		case len(children) > 0:
			return fmt.Errorf("%s: %w", clean, source.ErrNotEmpty)
		}
		return nil
	})
}

func (f *files) RemoveEmptyDir(ctx context.Context, dir string) error {
	return f.RemoveFolder(ctx, dir, true, nil)
}

func (f *files) checkParents(c *sftp.Client, clean string) error {
	dir := path.Dir(path.Join(f.base, clean))
	resolved, err := resolveDirectory(c, dir)
	if err != nil {
		return err
	}
	if resolved != dir {
		return fmt.Errorf("%s changed through a symbolic link: %w", dir, source.ErrExists)
	}
	return nil
}

func (f *files) Remove(ctx context.Context, p string) error {
	abs, err := f.abs(p)
	if err != nil {
		return err
	}
	clean, _ := source.CleanPath(p)
	if clean == "" {
		return source.ErrPathOutside
	}
	return f.do(ctx, func(c *sftp.Client) error {
		if err := f.checkParents(c, clean); err != nil {
			return err
		}
		fi, err := c.Lstat(abs)
		if err != nil {
			return mapErr(err)
		}
		if !fi.IsDir() {
			return mapErr(c.Remove(abs))
		}
		if err := c.RemoveDirectory(abs); err != nil {
			// SFTP 3 has no code for a folder that is not empty.
			if list, lerr := c.ReadDir(abs); lerr == nil && len(list) > 0 {
				return fmt.Errorf("%s: %w", clean, source.ErrNotEmpty)
			}
			return mapErr(err)
		}
		return nil
	})
}

// RENAME may refuse an existing target. A server that replaces one is
// handled by the caller's conflict policy.
func (f *files) Rename(ctx context.Context, from, to string) error {
	src, err := f.abs(from)
	if err != nil {
		return err
	}
	dst, err := f.abs(to)
	if err != nil {
		return err
	}
	return f.do(ctx, func(c *sftp.Client) error {
		if err := f.checkParents(c, from); err != nil {
			return err
		}
		if err := f.checkParents(c, to); err != nil {
			return err
		}
		if _, err := c.Lstat(src); err != nil {
			return mapErr(err)
		}
		err := c.Rename(src, dst)
		if err == nil {
			return nil
		}
		if _, serr := c.Lstat(dst); serr == nil {
			return fmt.Errorf("%s: %w", to, source.ErrExists)
		}
		return mapErr(err)
	})
}

func (f *files) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	abs, err := f.abs(p)
	if err != nil {
		return nil, err
	}
	clean, _ := source.CleanPath(p)
	s, err := f.pool.get(ctx)
	if err != nil {
		return nil, err
	}
	var file *sftp.File
	err = s.run(ctx, func(c *sftp.Client) error {
		e, err := stat(c, clean, abs)
		if err != nil {
			return err
		}
		if e.IsDir {
			return fmt.Errorf("%s is a folder: %w", clean, source.ErrExists)
		}
		if file, err = c.Open(abs); err != nil {
			return mapErr(err)
		}
		_, err = file.Seek(offset, io.SeekStart)
		return err
	})
	if err != nil {
		if file != nil {
			_ = file.Close()
		}
		f.pool.put(s, healthy(err))
		return nil, err
	}
	return &reader{file: file, sess: s, pool: f.pool, stop: context.AfterFunc(ctx, s.abort)}, nil
}

// reader is a download in progress; it holds its session until closed.
type reader struct {
	file *sftp.File
	sess *session
	pool *pool
	stop func() bool
	done bool
}

func (r *reader) Read(p []byte) (int, error) { return r.file.Read(p) }

// WriteTo lets io.Copy read with several requests in flight.
func (r *reader) WriteTo(w io.Writer) (int64, error) { return r.file.WriteTo(w) }

func (r *reader) Close() error {
	if r.done {
		return nil
	}
	r.done = true
	r.stop()
	err := r.file.Close()
	r.pool.put(r.sess, err == nil)
	if r.sess.broken() {
		return nil
	}
	return mapErr(err)
}

// cleanupTimeout bounds removing what a failed or canceled write left.
const cleanupTimeout = 30 * time.Second

const posixRename = "posix-rename@openssh.com"

// Write writes next to the file and replaces it once all of r is written:
// in one step with the POSIX rename of OpenSSH, else with the plain rename
// and, where that refuses the existing file, in steps (swap). The file is
// never written in place: a folder that takes no new file leaves no way to
// replace one that keeps it when the write fails, so that is refused.
func (f *files) Write(ctx context.Context, p string, r io.Reader) error {
	abs, err := f.abs(p)
	if err != nil {
		return err
	}
	clean, _ := source.CleanPath(p)
	if clean == "" {
		return fmt.Errorf("the root is a folder: %w", source.ErrExists)
	}
	// tmp is the temporary file for as long as it is to be removed.
	var (
		tmp, target, stage string
		refused            bool
	)
	err = f.do(ctx, func(c *sftp.Client) error {
		var orig os.FileInfo
		var err error
		if err := f.checkParents(c, clean); err != nil {
			return err
		}
		if target, orig, err = writeTarget(c, clean, abs); err != nil {
			return err
		}
		if target != f.base && !strings.HasPrefix(target, strings.TrimSuffix(f.base, "/")+"/") {
			return fmt.Errorf("%s resolves outside the connection: %w", clean, source.ErrPathOutside)
		}
		name := path.Join(path.Dir(target), source.TempName(path.Base(target)))
		if orig != nil {
			// OPEN has no creation-mode parameter in this client. Protect
			// the directory before the file exists, so another reader cannot
			// keep an open handle from before the mode is restricted.
			if err := c.Mkdir(name); err != nil {
				return mapErr(err)
			}
			stage = name
			if err := c.Chmod(stage, 0o700); err != nil {
				return mapErr(err)
			}
			fi, err := c.Lstat(stage)
			if err != nil {
				return mapErr(err)
			}
			if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
				return fmt.Errorf("server cannot protect temporary directory: %w", source.ErrPermission)
			}
			name = path.Join(stage, source.TempName(path.Base(target)))
		}
		file, err := c.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			if err = mapErr(err); orig != nil && errors.Is(err, source.ErrPermission) {
				return fmt.Errorf("%s cannot be replaced, its folder takes no new file: %w", clean, err)
			}
			return err
		}
		tmp = name
		if orig != nil {
			if err := preserveMode(file, orig); err != nil {
				return mapErr(errors.Join(err, file.Close()))
			}
		}
		if err := copyInto(ctx, file, r); err != nil {
			return err
		}
		if _, posix := c.HasExtension(posixRename); posix {
			err = c.PosixRename(tmp, target)
		} else if err = c.Rename(tmp, target); err != nil {
			refused = orig != nil && isReply(err)
		}
		if err == nil {
			tmp = ""
		}
		return mapErr(err)
	})
	if refused && ctx.Err() == nil {
		if err = f.swap(ctx, tmp, target); err == nil {
			tmp = ""
		}
	}
	if tmp != "" || stage != "" {
		rctx, cancel := cleanupContext(ctx)
		_ = f.do(rctx, func(c *sftp.Client) error {
			if tmp != "" {
				_ = c.Remove(tmp)
			}
			if stage != "" {
				return c.RemoveDirectory(stage)
			}
			return nil
		})
		cancel()
	}
	var displaced *source.DisplacedError
	if err != nil && ctx.Err() != nil && !errors.As(err, &displaced) {
		return errors.Join(ctx.Err(), err)
	}
	return err
}

func preserveMode(file *sftp.File, orig os.FileInfo) error {
	fi, err := file.Stat()
	if err != nil {
		return err
	}
	prev, ok := orig.Sys().(*sftp.FileStat)
	cur, hasOwner := fi.Sys().(*sftp.FileStat)
	if !ok || !hasOwner {
		return fmt.Errorf("server cannot report ownership: %w", source.ErrPermission)
	}
	if prev.UID != cur.UID || prev.GID != cur.GID {
		if err := file.Chown(int(prev.UID), int(prev.GID)); err != nil {
			return err
		}
	}
	if err := file.Chmod(orig.Mode().Perm()); err != nil {
		return err
	}
	fi, err = file.Stat()
	if err != nil {
		return err
	}
	cur, hasOwner = fi.Sys().(*sftp.FileStat)
	if !hasOwner || prev.UID != cur.UID || prev.GID != cur.GID || orig.Mode().Perm() != fi.Mode().Perm() {
		return fmt.Errorf("server cannot preserve ownership and permissions: %w", source.ErrPermission)
	}
	return nil
}

func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

// swap replaces target by the written tmp on a server whose rename refused
// to: target stands aside, tmp takes its name, and target is put back when
// that fails. With all of the data written a cancel no longer stops it: cut
// off between the steps, the file would be left under another name.
func (f *files) swap(ctx context.Context, tmp, target string) error {
	backup := path.Join(path.Dir(target), source.BackupName(path.Base(target)))
	sctx, cancel := cleanupContext(ctx)
	err := f.do(sctx, func(c *sftp.Client) error {
		return mapErr(source.Swap(swapOps(c), tmp, target, backup))
	})
	cancel()
	if err == nil {
		return nil
	}
	// Another session where this one is what failed.
	bctx, cancel := cleanupContext(ctx)
	defer cancel()
	var back error
	derr := f.do(bctx, func(c *sftp.Client) error {
		back = source.PutBack(swapOps(c), target, backup, err)
		var displaced *source.DisplacedError
		if errors.As(back, &displaced) {
			return back
		}
		return nil
	})
	if back == nil {
		// No session to look with.
		return source.PutBack(source.SwapOps{
			Exists: func(string) (bool, error) { return false, derr },
		}, target, backup, err)
	}
	return back
}

func swapOps(c *sftp.Client) source.SwapOps {
	return source.SwapOps{
		Rename: c.Rename,
		Remove: c.Remove,
		Exists: func(p string) (bool, error) {
			_, err := c.Lstat(p)
			if errors.Is(mapErr(err), source.ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		},
	}
}

// writeTarget is the file a write of abs replaces, and what is there now
// (nil for a new file): abs, or the file a symbolic link at abs points to,
// as writes go through links.
func writeTarget(c *sftp.Client, clean, abs string) (string, os.FileInfo, error) {
	fi, err := c.Lstat(abs)
	if errors.Is(mapErr(err), source.ErrNotFound) {
		return abs, nil, nil
	}
	if err != nil {
		return "", nil, mapErr(err)
	}
	target := abs
	if fi.Mode()&os.ModeSymlink != 0 {
		if target, err = c.RealPath(abs); err != nil {
			return "", nil, mapErr(err)
		}
		if fi, err = c.Stat(target); err != nil {
			return "", nil, mapErr(err)
		}
	}
	if fi.IsDir() {
		return "", nil, fmt.Errorf("%s is a folder: %w", clean, source.ErrExists)
	}
	return target, fi, nil
}

func copyInto(ctx context.Context, file *sftp.File, r io.Reader) error {
	_, werr := file.ReadFromWithConcurrency(ctxReader{ctx: ctx, r: r}, 0)
	return mapErr(errors.Join(werr, file.Close()))
}

// SetModTime sets the access and modification times (SFTP sets both).
func (f *files) SetModTime(ctx context.Context, p string, t time.Time) error {
	abs, err := f.abs(p)
	if err != nil {
		return err
	}
	clean, _ := source.CleanPath(p)
	if clean == "" {
		return source.ErrPathOutside
	}
	return f.do(ctx, func(c *sftp.Client) error {
		if err := f.checkParents(c, clean); err != nil {
			return err
		}
		info, err := c.Lstat(abs)
		if err != nil {
			return mapErr(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symbolic link: %w", clean, source.ErrPathOutside)
		}
		return mapErr(c.Chtimes(abs, t, t))
	})
}

func (f *files) Close() error { return nil }

func entry(p string, fi os.FileInfo) source.Entry {
	out := source.Entry{Path: p, IsDir: fi.IsDir(), ModTime: fi.ModTime()}
	if !out.IsDir {
		out.Size = fi.Size()
	}
	return out
}

func (f *files) resolvedDir(ctx context.Context, abs string) (string, error) {
	var resolved string
	err := f.do(ctx, func(c *sftp.Client) error {
		var err error
		resolved, err = resolveDirectory(c, abs)
		return err
	})
	return resolved, err
}

// Resolve every existing directory component, including the connection root.
// A destination may have a tail that rclone will create. A dangling link or
// an untraversable parent must not be mistaken for that missing tail.
func resolveDirectory(c *sftp.Client, abs string) (string, error) {
	if !path.IsAbs(abs) {
		return "", fmt.Errorf("server returned relative path %q", abs)
	}
	pending := strings.Split(strings.Trim(abs, "/"), "/")
	dir := "/"
	for links := 0; len(pending) != 0; {
		name := pending[0]
		pending = pending[1:]
		dir = path.Join(dir, name)
		fi, err := c.Lstat(dir)
		if errors.Is(mapErr(err), source.ErrNotFound) {
			return path.Join(dir, strings.Join(pending, "/")), nil
		}
		if err != nil {
			return "", mapErr(err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			resolved, err := c.RealPath(dir)
			if err != nil {
				return "", mapErr(err)
			}
			links++
			if !path.IsAbs(resolved) || resolved == dir || links > 40 {
				return "", fmt.Errorf("server cannot resolve symbolic link %s: %w", dir, source.ErrExists)
			}
			if _, err := c.Stat(resolved); err != nil {
				return "", mapErr(err)
			}
			pending = append(strings.Split(strings.Trim(resolved, "/"), "/"), pending...)
			dir = "/"
			continue
		}
		if !fi.IsDir() {
			return "", fmt.Errorf("%s is not a directory: %w", dir, source.ErrExists)
		}
	}
	return dir, nil
}

// realPath asks the server for the absolute form of p.
func realPath(ctx context.Context, s *session, p string) (string, error) {
	var abs string
	err := s.run(ctx, func(c *sftp.Client) error {
		var err error
		abs, err = c.RealPath(p)
		return err
	})
	return abs, mapErr(err)
}

// alive checks an idle session with a request.
func alive(ctx context.Context, s *session) bool {
	_, err := realPath(ctx, s, ".")
	return err == nil
}

// healthy tells whether a session is fine after an operation that ended
// with err: no error, or one the server answered with.
func healthy(err error) bool {
	if err == nil || isReply(err) {
		return true
	}
	for _, e := range []error{source.ErrNotFound, source.ErrExists, source.ErrNotEmpty,
		source.ErrPermission, source.ErrPathOutside, source.ErrLinkedFolder} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// isReply tells an error the server answered with: the session is fine.
func isReply(err error) bool {
	var se *sftp.StatusError
	if errors.As(err, &se) {
		return se.FxCode() != sftp.ErrSSHFxConnectionLost && se.FxCode() != sftp.ErrSSHFxNoConnection
	}
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)
}

// SFTP status codes of later versions than 3, which some servers send.
const (
	fxNoSuchPath        = 10
	fxFileAlreadyExists = 11
	fxWriteProtect      = 12
	fxDirNotEmpty       = 18
	fxCannotDelete      = 22
)

// mapErr turns a refusal of the server into an error of source. Version 3,
// which OpenSSH speaks, has only "no such file", "permission denied" and a
// general failure: callers rule out the other causes of a failure where
// they matter (a folder that is not empty, a target that exists).
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %v", source.ErrNotFound, err)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%w: %v", source.ErrPermission, err)
	}
	var se *sftp.StatusError
	if !errors.As(err, &se) {
		return err
	}
	switch se.FxCode() {
	case sftp.ErrSSHFxNoSuchFile, fxNoSuchPath:
		return fmt.Errorf("%w: %v", source.ErrNotFound, err)
	case sftp.ErrSSHFxPermissionDenied, fxWriteProtect, fxCannotDelete:
		return fmt.Errorf("%w: %v", source.ErrPermission, err)
	case fxFileAlreadyExists:
		return fmt.Errorf("%w: %v", source.ErrExists, err)
	case fxDirNotEmpty:
		return fmt.Errorf("%w: %v", source.ErrNotEmpty, err)
	}
	return err
}

// ctxReader stops an upload when the context ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (f *files) CheckMoveReplacement(ctx context.Context, from, to string) error {
	return fmt.Errorf("cannot preserve the access permissions of %s while replacing it with %s: %w", to, from, source.ErrPermission)
}
