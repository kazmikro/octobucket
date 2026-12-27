package testdir

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"octobucket/backend/internal/retry"
	"octobucket/backend/internal/source"
)

var (
	_ source.FilesRuntime  = Runtime{}
	_ source.Files         = (*files)(nil)
	_ source.TimeSetter    = (*files)(nil)
	_ source.DescentLister = (*files)(nil)
)

// Files opens the folder of the target.
func (r Runtime) Files(ctx context.Context, t source.Target) (source.Files, error) {
	s, err := decode(t.Settings)
	if err != nil {
		return nil, err
	}
	if variant(t.Provider).trust {
		if err := checkIdentity(s); err != nil {
			return nil, err
		}
	}
	if variant(t.Provider).signIn {
		if err := r.signedIn(ctx, t); err != nil {
			return nil, err
		}
	}
	f := &files{root: s.Root}
	if variant(t.Provider).paths {
		f.throttle = r.throttle
	}
	return f, nil
}

type files struct {
	root     string
	throttle *throttle
}

// throttleWait is what a throttled call is asked to wait.
const throttleWait = 2 * time.Second

var errThrottled = errors.New("too many requests (testdir throttle)")

// throttle answers every n-th call as a storage with a rate limit does
// (429 with Retry-After), shared by the files of a runtime.
type throttle struct {
	every int64
	calls atomic.Int64
}

// call runs op as a kind runs a request to its storage: through retry,
// which waits what a throttled call is asked to and reports it.
func (f *files) call(ctx context.Context, op func() error) error {
	if f.throttle == nil {
		return op()
	}
	return retry.Do(ctx, retry.Policy{}, func(context.Context) error {
		if f.throttle.calls.Add(1)%f.throttle.every == 0 {
			return retry.Later(errThrottled, throttleWait)
		}
		return op()
	})
}

func (f *files) abs(p string) (string, error) {
	clean, err := source.CleanPath(p)
	if err != nil {
		return "", err
	}
	return filepath.Join(f.root, filepath.FromSlash(clean)), nil
}

func (f *files) List(ctx context.Context, dir string) ([]source.Entry, error) {
	var out []source.Entry
	err := f.call(ctx, func() error {
		var err error
		out, err = f.list(ctx, dir)
		return err
	})
	return out, err
}

func (f *files) list(ctx context.Context, dir string) ([]source.Entry, error) {
	abs, err := f.abs(dir)
	if err != nil {
		return nil, err
	}
	des, err := os.ReadDir(abs)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]source.Entry, 0, len(des))
	for _, de := range des {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fi, err := de.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, mapErr(err)
		}
		out = append(out, entry(source.JoinPath(dir, de.Name()), fi))
	}
	return out, nil
}

// ListDescent refuses a dir reached through a link: os.ReadDir follows them.
func (f *files) ListDescent(ctx context.Context, dir string) ([]source.Entry, error) {
	clean, err := source.CleanPath(dir)
	if err != nil {
		return nil, err
	}
	var at string
	for _, el := range strings.Split(clean, "/") {
		if el == "" {
			continue
		}
		at = source.JoinPath(at, el)
		abs, _ := f.abs(at)
		fi, err := os.Lstat(abs)
		if err != nil {
			return nil, mapErr(err)
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			return nil, fmt.Errorf("%s: %w", at, source.ErrLinkedFolder)
		case !fi.IsDir():
			return nil, fmt.Errorf("%s is not a folder: %w", at, source.ErrExists)
		}
	}
	return f.List(ctx, dir)
}

func (f *files) Stat(ctx context.Context, p string) (source.Entry, error) {
	var e source.Entry
	err := f.call(ctx, func() error {
		var err error
		e, err = f.stat(p)
		return err
	})
	return e, err
}

func (f *files) stat(p string) (source.Entry, error) {
	abs, err := f.abs(p)
	if err != nil {
		return source.Entry{}, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return source.Entry{}, mapErr(err)
	}
	clean, _ := source.CleanPath(p)
	return entry(clean, fi), nil
}

func (f *files) Mkdir(ctx context.Context, p string) error {
	return f.call(ctx, func() error {
		abs, err := f.abs(p)
		if err != nil {
			return err
		}
		return mapErr(os.MkdirAll(abs, 0o755))
	})
}

func (f *files) Remove(ctx context.Context, p string) error {
	return f.call(ctx, func() error {
		abs, err := f.abs(p)
		if err != nil {
			return err
		}
		return mapErr(os.Remove(abs))
	})
}

func (f *files) Rename(ctx context.Context, from, to string) error {
	return f.call(ctx, func() error { return f.rename(from, to) })
}

func (f *files) rename(from, to string) error {
	src, err := f.abs(from)
	if err != nil {
		return err
	}
	dst, err := f.abs(to)
	if err != nil {
		return err
	}
	if _, err := os.Stat(src); err != nil {
		return mapErr(err)
	}
	return mapErr(os.Rename(src, dst))
}

func (f *files) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	var rc io.ReadCloser
	err := f.call(ctx, func() error {
		var err error
		rc, err = f.open(p, offset)
		return err
	})
	return rc, err
}

func (f *files) open(p string, offset int64) (io.ReadCloser, error) {
	abs, err := f.abs(p)
	if err != nil {
		return nil, err
	}
	fh, err := os.Open(abs)
	if err != nil {
		return nil, mapErr(err)
	}
	if fi, err := fh.Stat(); err == nil && fi.IsDir() {
		fh.Close()
		return nil, fmt.Errorf("%s is a folder: %w", p, source.ErrExists)
	}
	if _, err := fh.Seek(offset, io.SeekStart); err != nil {
		fh.Close()
		return nil, err
	}
	return fh, nil
}

// Write writes next to p and renames onto p once all of r is written.
func (f *files) Write(ctx context.Context, p string, r io.Reader) error {
	return f.write(ctx, p, r, os.Rename)
}

func (f *files) WriteNew(ctx context.Context, p string, r io.Reader) error {
	return f.write(ctx, p, r, func(tmp, dst string) error {
		if err := os.Link(tmp, dst); err != nil {
			return err
		}
		return os.Remove(tmp)
	})
}

func (f *files) write(ctx context.Context, p string, r io.Reader, publish func(string, string) error) error {
	// Throttled before anything is read: a retry would lose what was.
	if err := f.call(ctx, func() error { return nil }); err != nil {
		return err
	}
	abs, err := f.abs(p)
	if err != nil {
		return err
	}
	if abs == filepath.Clean(f.root) {
		return fmt.Errorf("the root is a folder: %w", source.ErrExists)
	}
	tmp := filepath.Join(filepath.Dir(abs), source.TempName(filepath.Base(abs)))
	fh, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return mapErr(err)
	}
	_, err = io.Copy(fh, ctxReader{ctx: ctx, r: r})
	if err = errors.Join(err, fh.Close()); err == nil {
		err = mapErr(publish(tmp, abs))
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (f *files) SetModTime(ctx context.Context, p string, t time.Time) error {
	return f.call(ctx, func() error {
		abs, err := f.abs(p)
		if err != nil {
			return err
		}
		return mapErr(os.Chtimes(abs, t, t))
	})
}

func (f *files) Close() error { return nil }

func entry(p string, fi os.FileInfo) source.Entry {
	e := source.Entry{Path: p, IsDir: fi.IsDir(), ModTime: fi.ModTime()}
	if !e.IsDir {
		e.Size = fi.Size()
	}
	return e
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%w: %v", source.ErrNotFound, err)
	case errors.Is(err, syscall.ENOTEMPTY), errors.Is(err, syscall.EEXIST) && isDirErr(err):
		return fmt.Errorf("%w: %v", source.ErrNotEmpty, err)
	case errors.Is(err, os.ErrExist), errors.Is(err, syscall.ENOTDIR):
		return fmt.Errorf("%w: %v", source.ErrExists, err)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("%w: %v", source.ErrPermission, err)
	}
	return err
}

// isDirErr: rmdir reports a folder with entries as EEXIST on some systems.
func isDirErr(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe) && pe.Op == "remove"
}

// ctxReader stops a copy when the context ends.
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
