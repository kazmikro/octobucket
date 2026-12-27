package ftpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"path"
	"strings"
	"time"

	"github.com/jlaffaye/ftp"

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
	feat features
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
func (f *files) do(ctx context.Context, fn func(sc *ftp.ServerConn) error) error {
	c, err := f.pool.get(ctx)
	if err != nil {
		return err
	}
	err = c.run(ctx, fn)
	f.pool.put(c, healthy(err))
	return err
}

func (f *files) List(ctx context.Context, dir string) ([]source.Entry, error) {
	return f.list(ctx, dir, false)
}

// ListDescent is List for recursive operations. Servers that follow links
// in their listings (ProFTPD with ShowSymlinks off) show a link to a folder
// as the folder, and the whole tree it leads to, possibly outside the root,
// would be walked, copied or deleted as part of the folder. A folder entry
// that carries a size is taken for such a link: ProFTPD gives it the size
// of the link, a real folder none. dir itself is checked by checkFolder.
func (f *files) ListDescent(ctx context.Context, dir string) ([]source.Entry, error) {
	return f.list(ctx, dir, true)
}

func (f *files) list(ctx context.Context, dir string, descent bool) ([]source.Entry, error) {
	abs, err := f.abs(dir)
	if err != nil {
		return nil, err
	}
	clean, _ := source.CleanPath(dir)
	var list []*ftp.Entry
	err = f.do(ctx, func(sc *ftp.ServerConn) error {
		if descent && clean != "" {
			if err := f.checkFolder(sc, clean, abs); err != nil {
				return err
			}
		}
		// LIST of a missing folder or of a file succeeds on some servers
		// (vsftpd); CWD tells.
		if !f.feat.mlsd {
			if err := sc.ChangeDir(abs); err != nil {
				return err
			}
		}
		var err error
		list, err = sc.List(abs)
		return err
	})
	if err != nil {
		return nil, mapErr(err, source.ErrNotFound)
	}
	out := make([]source.Entry, 0, len(list))
	for _, e := range list {
		if e.Name == "." || e.Name == ".." || e.Name == "" {
			continue
		}
		// LIST of some servers names entries with the path asked for.
		name := path.Base(e.Name)
		out = append(out, entry(source.JoinPath(clean, name), e))
		if descent && e.Type == ftp.EntryTypeFolder && e.Size != 0 {
			out[len(out)-1].IsDir = false
			out[len(out)-1].Size = int64(e.Size)
		}
	}
	return out, nil
}

// checkFolder establishes that abs is a folder of its own, reached from the
// base through folders only, before a recursive operation goes into it:
// MLST must show a folder without a size (see ListDescent), and the working
// directory in it, as the server resolves it, must be where the path leads
// from the working directory in the base. The second check finds the links
// of servers that resolve the working directory (vsftpd, ProFTPD with
// ShowSymlinks on); ProFTPD with ShowSymlinks off keeps the path as given,
// which only the first check sees through.
func (f *files) checkFolder(sc *ftp.ServerConn, clean, abs string) error {
	linked := func(why string) error {
		return fmt.Errorf("%s: %s: %w", clean, why, source.ErrLinkedFolder)
	}
	if f.feat.mlsd {
		e, err := sc.GetEntry(abs)
		if err != nil {
			return mapErr(err, source.ErrNotFound)
		}
		if e.Type != ftp.EntryTypeFolder || e.Size != 0 {
			return linked("MLST does not describe a folder of its own")
		}
	}
	if err := sc.ChangeDir(f.base); err != nil {
		return mapErr(err, source.ErrNotFound)
	}
	base, err := workingDir(sc)
	if err != nil {
		return linked(err.Error())
	}
	if err := sc.ChangeDir(abs); err != nil {
		return mapErr(err, source.ErrNotFound)
	}
	here, err := workingDir(sc)
	if err != nil {
		return linked(err.Error())
	}
	if want := path.Join(base, clean); here != want {
		return linked(fmt.Sprintf("the server resolves it to %s, not %s", here, want))
	}
	return nil
}

// workingDir is the answer of PWD: an absolute path, quotes in it doubled.
func workingDir(sc *ftp.ServerConn) (string, error) {
	dir, err := sc.CurrentDir()
	if err != nil {
		return "", fmt.Errorf("working directory unknown: %w", err)
	}
	dir = strings.ReplaceAll(dir, `""`, `"`)
	if !path.IsAbs(dir) {
		return "", fmt.Errorf("working directory %q is not an absolute path", dir)
	}
	return path.Clean(dir), nil
}

func (f *files) Stat(ctx context.Context, p string) (source.Entry, error) {
	abs, err := f.abs(p)
	if err != nil {
		return source.Entry{}, err
	}
	clean, _ := source.CleanPath(p)
	var out source.Entry
	err = f.do(ctx, func(sc *ftp.ServerConn) error {
		var err error
		out, err = f.stat(sc, clean, abs)
		return err
	})
	return out, err
}

func (f *files) stat(sc *ftp.ServerConn, clean, abs string) (source.Entry, error) {
	if clean == "" {
		if err := sc.ChangeDir(abs); err != nil {
			return source.Entry{}, mapErr(err, source.ErrNotFound)
		}
		return source.Entry{IsDir: true}, nil
	}
	if f.feat.mlsd {
		e, err := sc.GetEntry(abs)
		if err != nil {
			return source.Entry{}, mapErr(err, source.ErrNotFound)
		}
		return entry(clean, e), nil
	}
	// Without MLST: a folder is what CWD enters, a file is found in the
	// listing of its folder.
	if sc.ChangeDir(abs) == nil {
		return source.Entry{Path: clean, IsDir: true}, nil
	}
	parent := path.Dir(abs)
	if err := sc.ChangeDir(parent); err != nil {
		return source.Entry{}, mapErr(err, source.ErrNotFound)
	}
	list, err := sc.List(parent)
	if err != nil {
		return source.Entry{}, mapErr(err, source.ErrNotFound)
	}
	name := path.Base(abs)
	for _, e := range list {
		if path.Base(e.Name) != name {
			continue
		}
		out := entry(clean, e)
		// LIST times are to the minute at best; MDTM has the seconds.
		if !out.IsDir && f.feat.mdtm {
			if t, err := sc.GetTime(abs); err == nil {
				out.ModTime = t
			}
		}
		return out, nil
	}
	return source.Entry{}, fmt.Errorf("%s: %w", clean, source.ErrNotFound)
}

func (f *files) Mkdir(ctx context.Context, p string) error {
	clean, err := source.CleanPath(p)
	if err != nil {
		return err
	}
	return f.do(ctx, func(sc *ftp.ServerConn) error {
		var dir string
		for _, el := range strings.Split(clean, "/") {
			if el == "" {
				continue
			}
			dir = source.JoinPath(dir, el)
			abs := path.Join(f.base, dir)
			e, err := f.stat(sc, dir, abs)
			switch {
			case err == nil && e.IsDir:
				continue
			case err == nil:
				return fmt.Errorf("%s is a file: %w", dir, source.ErrExists)
			case !errors.Is(err, source.ErrNotFound):
				return err
			}
			if err := sc.MakeDir(abs); err != nil {
				// Another session may have made it meanwhile (copies run in
				// parallel and make the same folders).
				if e, serr := f.stat(sc, dir, abs); serr == nil && e.IsDir {
					continue
				}
				return mapErr(err, source.ErrPermission)
			}
		}
		return nil
	})
}

func (f *files) Remove(ctx context.Context, p string) error {
	abs, err := f.abs(p)
	if err != nil {
		return err
	}
	clean, _ := source.CleanPath(p)
	return f.do(ctx, func(sc *ftp.ServerConn) error {
		e, err := f.stat(sc, clean, abs)
		if err != nil {
			return err
		}
		if !e.IsDir {
			return mapErr(sc.Delete(abs), source.ErrPermission)
		}
		if err := sc.RemoveDir(abs); err != nil {
			// MLST and CWD follow links: what they take for a folder may be a
			// link to one, which RMD refuses as no folder. DELE removes the
			// link, not what it points to, and refuses a folder.
			if sc.Delete(abs) == nil {
				return nil
			}
			if list, lerr := sc.List(abs); lerr == nil && hasEntries(list) {
				return fmt.Errorf("%s: %w", clean, source.ErrNotEmpty)
			}
			return mapErr(err, source.ErrPermission)
		}
		return nil
	})
}

func hasEntries(list []*ftp.Entry) bool {
	for _, e := range list {
		if e.Name != "." && e.Name != ".." {
			return true
		}
	}
	return false
}

func (f *files) Rename(ctx context.Context, from, to string) error {
	src, err := f.abs(from)
	if err != nil {
		return err
	}
	dst, err := f.abs(to)
	if err != nil {
		return err
	}
	clean, _ := source.CleanPath(from)
	return f.do(ctx, func(sc *ftp.ServerConn) error {
		if _, err := f.stat(sc, clean, src); err != nil {
			return err
		}
		return mapErr(sc.Rename(src, dst), source.ErrPermission)
	})
}

func (f *files) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	abs, err := f.abs(p)
	if err != nil {
		return nil, err
	}
	clean, _ := source.CleanPath(p)
	c, err := f.pool.get(ctx)
	if err != nil {
		return nil, err
	}
	var resp *ftp.Response
	var remaining int64
	err = c.run(ctx, func(sc *ftp.ServerConn) error {
		e, err := f.stat(sc, clean, abs)
		if err != nil {
			return err
		}
		if e.IsDir {
			return fmt.Errorf("%s is a folder: %w", clean, source.ErrExists)
		}
		remaining = max(0, e.Size-offset)
		resp, err = sc.RetrFrom(abs, uint64(offset))
		return mapErr(err, source.ErrPermission)
	})
	if err != nil {
		f.pool.put(c, healthy(err))
		return nil, err
	}
	return &reader{resp: resp, conn: c, pool: f.pool, remaining: remaining, stop: context.AfterFunc(ctx, c.abort)}, nil
}

// reader is a download in progress; it holds its session until closed.
type reader struct {
	remaining int64
	resp      *ftp.Response
	conn      *conn
	pool      *pool
	stop      func() bool
	done      bool
}

func (r *reader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	n, err := r.resp.Read(p)
	r.remaining -= int64(n)
	if err == io.EOF {
		// Data EOF is provisional until the control channel confirms RETR.
		if finalErr := r.finish(); finalErr != nil {
			return n, finalErr
		}
		if r.remaining != 0 {
			return n, fmt.Errorf("transfer length differs from file size by %d bytes", r.remaining)
		}
	}
	return n, err
}

func (r *reader) Close() error {
	if r.done {
		return nil
	}
	err := r.finish()
	// A download closed before its end makes the server report an aborted
	// transfer: not an error of the caller's.
	if isReply(err) {
		return nil
	}
	return err
}

func (r *reader) finish() error {
	r.done = true
	err := r.resp.Close()
	r.stop()
	// Some servers follow an abort reply with another reply. Discard that
	// session so the next command cannot consume the wrong reply.
	r.pool.put(r.conn, err == nil)
	return err
}

// cleanupTimeout bounds removing what a failed or canceled write left.
const cleanupTimeout = 30 * time.Second

// FTP listings do not expose trustworthy POSIX access modes. Publishing
// a freshly created temporary file over an existing target can disclose
// its replacement to other server users.
func (f *files) Write(ctx context.Context, p string, r io.Reader) error {
	abs, err := f.abs(p)
	if err != nil {
		return err
	}
	clean, _ := source.CleanPath(p)
	if clean == "" {
		return fmt.Errorf("the root is a folder: %w", source.ErrExists)
	}
	tmp := path.Join(path.Dir(abs), source.TempName(path.Base(abs)))
	var stored bool
	err = f.do(ctx, func(sc *ftp.ServerConn) error {
		check := func() error {
			// A successful parent listing distinguishes an absent target
			// from an MLST denied with the same 550 as a missing file.
			entries, err := sc.List(path.Dir(abs))
			if err != nil {
				return mapErr(err, source.ErrPermission)
			}
			for _, e := range entries {
				if path.Base(e.Name) == path.Base(abs) {
					return fmt.Errorf("%s: FTP cannot preserve access permissions on replacement: %w", clean, source.ErrPermission)
				}
			}
			return nil
		}
		if err := check(); err != nil {
			return err
		}
		stored = true
		if err := sc.Stor(tmp, ctxReader{ctx: ctx, r: r}); err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		return sc.Rename(tmp, abs)
	})
	if err != nil && stored {
		rctx, cancel := cleanupContext(ctx)
		_ = f.do(rctx, func(sc *ftp.ServerConn) error { return sc.Delete(tmp) })
		cancel()
	}
	return mapErr(err, source.ErrPermission)
}

func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

// SetModTime sets the time with MFMT, or with MDTM where only that works
// (vsftpd); it is errors.ErrUnsupported on a server that has neither.
func (f *files) SetModTime(ctx context.Context, p string, t time.Time) error {
	abs, err := f.abs(p)
	if err != nil {
		return err
	}
	if !f.feat.mfmt && !f.feat.mdtm {
		return errors.ErrUnsupported
	}
	return f.do(ctx, func(sc *ftp.ServerConn) error {
		return mapErr(sc.SetTime(abs, t.Truncate(time.Second)), source.ErrNotFound)
	})
}

func (f *files) Close() error { return nil }

func entry(p string, e *ftp.Entry) source.Entry {
	out := source.Entry{Path: p, IsDir: e.Type == ftp.EntryTypeFolder, ModTime: e.Time}
	if !out.IsDir {
		out.Size = int64(e.Size)
	}
	return out
}

// healthy tells whether a session is fine after an operation that ended
// with err: no error, a refusal of the server or one found from its answers.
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
	var te *textproto.Error
	return errors.As(err, &te)
}

// mapErr turns a refusal of the server into an error of source. FTP answers
// most refusals with 550, whatever the cause: on550 is what it means where
// the caller has ruled the other causes out.
func mapErr(err error, on550 error) error {
	var te *textproto.Error
	if err == nil || !errors.As(err, &te) {
		return err
	}
	switch te.Code {
	case ftp.StatusFileUnavailable:
		if on550 == nil {
			on550 = source.ErrNotFound
		}
		return fmt.Errorf("%w: %v", on550, err)
	case ftp.StatusNotLoggedIn, ftp.StatusFileActionIgnored, ftp.StatusBadFileName:
		return fmt.Errorf("%w: %v", source.ErrPermission, err)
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

func (f *files) RemoveEmptyDir(ctx context.Context, dir string) error {
	abs, err := f.abs(dir)
	if err != nil {
		return err
	}
	return f.do(ctx, func(sc *ftp.ServerConn) error {
		err := sc.RemoveDir(abs)
		if err != nil {
			if list, lerr := sc.List(abs); lerr == nil && hasEntries(list) {
				return nil
			}
		}
		return mapErr(err, source.ErrPermission)
	})
}

func (f *files) CheckMoveReplacement(ctx context.Context, from, to string) error {
	return fmt.Errorf("cannot preserve the access permissions of %s while replacing it with %s: %w", to, from, source.ErrPermission)
}
