// Package relay copies an object between two storages that have no copy of
// their own between them: through this computer, downloaded into a
// temporary file and uploaded from it.
package relay

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"syscall"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Details of the errors of Copy.
const (
	// DetailSourceChanged: the source was replaced while it was read; nothing
	// was written.
	DetailSourceChanged = "copySourceChanged"
	// DetailTempNoSpace: the temporary folder has no room for the object.
	DetailTempNoSpace = "copyTempNoSpace"
)

func Details() []string { return []string{DetailSourceChanged, DetailTempNoSpace} }

// Dir holds the temporary files of the copies of one backend. It makes its
// folder on first use, under the system's temporary folder: a folder of its
// own, as backends of other configurations may run side by side. Safe for
// concurrent use; the zero value is ready.
type Dir struct {
	mu   sync.Mutex
	path string
}

// Close removes the folder with what is left in it. Copies must have ended.
func (d *Dir) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.path == "" {
		return nil
	}
	err := os.RemoveAll(d.path)
	d.path = ""
	return err
}

func (d *Dir) create() (*os.File, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.path == "" {
		p, err := os.MkdirTemp("", "octobucket-copy-*")
		if err != nil {
			return nil, err
		}
		d.path = p
	}
	return os.CreateTemp(d.path, "object-*")
}

// Copy copies the object ref of src, read with ro, to key of dst, written
// with wo. Copied.Source is the object as its HEAD showed it before it was
// read; the object is read again by HEAD after the download, and a source
// that changed meanwhile is not written (DetailSourceChanged), so what a
// move removes by Copied.Source is what was written. A folder (a key
// ending in "/") is made with CreateFolder. The temporary file is removed
// before Copy returns.
func (d *Dir) Copy(
	ctx context.Context, src source.Objects, ref source.ObjectRef, ro source.ReadOptions,
	dst source.Objects, key string, wo source.WriteOptions,
) (source.Copied, error) {
	before, err := src.Head(ctx, ref, ro)
	if err != nil {
		return source.Copied{}, err
	}
	if wo.ContentType == "" {
		wo.ContentType = before.ContentType
	}
	if strings.HasSuffix(key, "/") {
		_, w, err := dst.CreateFolder(ctx, key, wo)
		if err != nil {
			return source.Copied{}, err
		}
		return copied(w, before), nil
	}
	f, err := d.create()
	if err != nil {
		return source.Copied{}, tempError(err)
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(f.Name())
	}()
	tf := &tempFile{f: f}
	if _, err := src.Download(ctx, ref, tf, ro); err != nil {
		if werr := tf.writeErr(); werr != nil && ctx.Err() == nil {
			return source.Copied{}, tempError(werr)
		}
		return source.Copied{}, err
	}
	fi, err := f.Stat()
	if err != nil {
		return source.Copied{}, tempError(err)
	}
	after, err := src.Head(ctx, ref, ro)
	if err != nil {
		return source.Copied{}, err
	}
	if fi.Size() != before.Size || !sameObject(before, after) {
		return source.Copied{}, rpc.Errorf(rpc.KindConflict,
			"%s changed while it was copied; nothing was written", ref.Key).WithDetail(DetailSourceChanged)
	}
	if wo.ModTime.IsZero() {
		wo.ModTime = before.LastModified
	}
	w, err := dst.Upload(ctx, key, f, before.Size, nil, wo)
	if err != nil {
		return source.Copied{}, err
	}
	return copied(w, before), nil
}

func copied(w source.Written, src source.ObjectInfo) source.Copied {
	return source.Copied{VersionID: w.VersionID, ETag: w.ETag, WithoutKey: w.WithoutKey, Source: src}
}

func sameObject(a, b source.ObjectInfo) bool {
	return a.Size == b.Size && a.ETag == b.ETag && a.VersionID == b.VersionID &&
		a.LastModified.Equal(b.LastModified)
}

func tempError(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return rpc.Errorf(rpc.KindInternal, "the temporary folder has no room for the copy: %v", err).
			WithDetail(DetailTempNoSpace)
	}
	return rpc.Errorf(rpc.KindInternal, "temporary file of the copy: %v", err)
}

// tempFile keeps the first error of writing the temporary file: a storage
// reports a failed write as an error of its own, and a full disk is the
// user's to fix.
type tempFile struct {
	f *os.File

	mu  sync.Mutex
	err error
}

func (t *tempFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := t.f.WriteAt(p, off)
	if err != nil {
		t.mu.Lock()
		if t.err == nil {
			t.err = err
		}
		t.mu.Unlock()
	}
	return n, err
}

func (t *tempFile) writeErr() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}
