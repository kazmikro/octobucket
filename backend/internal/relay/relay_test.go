package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// memObjects is a storage in memory; its ETag counts the writes of a key.
type memObjects struct {
	mu      sync.Mutex
	data    map[string][]byte
	etags   map[string]int
	writes  int
	folders []string
	written source.WriteOptions
	// onDownload runs after the object was read and before Download
	// returns: a writer at work meanwhile.
	onDownload func()
	// uploadErr fails every upload.
	uploadErr error
}

func newMem(objects map[string]string) *memObjects {
	m := &memObjects{data: make(map[string][]byte), etags: make(map[string]int)}
	for k, v := range objects {
		m.put(k, []byte(v))
	}
	return m
}

func (m *memObjects) put(key string, b []byte) {
	m.writes++
	m.data[key] = b
	m.etags[key] = m.writes
}

func (m *memObjects) get(key string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.data[key]
	return string(b), ok
}

func (m *memObjects) List(context.Context, source.ListRequest) (source.ObjectPage, error) {
	return source.ObjectPage{}, errors.New("not used")
}

func (m *memObjects) Head(_ context.Context, ref source.ObjectRef, _ source.ReadOptions) (source.ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.data[ref.Key]
	if !ok {
		return source.ObjectInfo{}, rpc.Errorf(rpc.KindNotFound, "no %s", ref.Key)
	}
	return source.ObjectInfo{
		Key: ref.Key, Size: int64(len(b)), ETag: fmt.Sprint(m.etags[ref.Key]),
		LastModified: time.Unix(int64(m.etags[ref.Key]), 0), ContentType: "text/plain",
	}, nil
}

func (m *memObjects) CreateFolder(_ context.Context, prefix string, _ source.WriteOptions) (string, source.Written, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.folders = append(m.folders, prefix)
	return prefix, source.Written{ETag: "folder"}, nil
}

func (m *memObjects) Delete(context.Context, []string, []string, func(int, int)) (source.DeleteResult, error) {
	return source.DeleteResult{}, errors.New("not used")
}

func (m *memObjects) Upload(
	ctx context.Context, key string, src io.ReaderAt, size int64, _ source.Meter, o source.WriteOptions,
) (source.Written, error) {
	if m.uploadErr != nil {
		return source.Written{}, m.uploadErr
	}
	b := make([]byte, size)
	if _, err := src.ReadAt(b, 0); err != nil && !errors.Is(err, io.EOF) {
		return source.Written{}, err
	}
	if err := ctx.Err(); err != nil {
		return source.Written{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data[key]; ok && o.IfAbsent {
		return source.Written{}, source.ErrExists
	}
	m.put(key, b)
	m.written = o
	return source.Written{ETag: fmt.Sprint(m.etags[key])}, nil
}

func (m *memObjects) Download(
	_ context.Context, ref source.ObjectRef, w io.WriterAt, _ source.ReadOptions,
) (source.Downloaded, error) {
	m.mu.Lock()
	b, ok := m.data[ref.Key]
	m.mu.Unlock()
	if !ok {
		return source.Downloaded{}, rpc.Errorf(rpc.KindNotFound, "no %s", ref.Key)
	}
	if _, err := w.WriteAt(b, 0); err != nil {
		return source.Downloaded{}, err
	}
	if m.onDownload != nil {
		m.onDownload()
	}
	return source.Downloaded{}, nil
}

func (m *memObjects) Close() error { return nil }

// tempFiles is what is left in the folder of d.
func tempFiles(t *testing.T, d *Dir) []os.DirEntry {
	t.Helper()
	d.mu.Lock()
	p := d.path
	d.mu.Unlock()
	if p == "" {
		return nil
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		t.Fatalf("os.ReadDir: %v", err)
	}
	return entries
}

func TestCopy(t *testing.T) {
	var d Dir
	defer d.Close()
	src, dst := newMem(map[string]string{"a/x": "hello"}), newMem(nil)
	got, err := d.Copy(t.Context(), src, source.ObjectRef{Key: "a/x"}, source.ReadOptions{},
		dst, "b/x", source.WriteOptions{IfAbsent: true})
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if v, _ := dst.get("b/x"); v != "hello" {
		t.Errorf("destination = %q, want hello", v)
	}
	if got.Source.Key != "a/x" || got.Source.Size != 5 || got.Source.ETag != "1" || got.ETag != "1" {
		t.Errorf("Copy() = %+v", got)
	}
	if !dst.written.IfAbsent || dst.written.ContentType != "text/plain" ||
		!dst.written.ModTime.Equal(time.Unix(1, 0)) {
		t.Errorf("written with %+v, want IfAbsent, the source's content type and time", dst.written)
	}
	if left := tempFiles(t, &d); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestCopyFolder(t *testing.T) {
	var d Dir
	defer d.Close()
	src, dst := newMem(map[string]string{"a/": ""}), newMem(nil)
	got, err := d.Copy(t.Context(), src, source.ObjectRef{Key: "a/"}, source.ReadOptions{},
		dst, "b/a/", source.WriteOptions{})
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if len(dst.folders) != 1 || dst.folders[0] != "b/a/" || got.Source.Key != "a/" || got.ETag != "folder" {
		t.Errorf("Copy() = %+v, folders %q", got, dst.folders)
	}
}

func TestCopySourceChanged(t *testing.T) {
	var d Dir
	defer d.Close()
	src, dst := newMem(map[string]string{"x": "old"}), newMem(nil)
	src.onDownload = func() {
		src.mu.Lock()
		src.put("x", []byte("new"))
		src.mu.Unlock()
	}
	_, err := d.Copy(t.Context(), src, source.ObjectRef{Key: "x"}, source.ReadOptions{},
		dst, "x", source.WriteOptions{})
	if e := rpc.AsError(err); e.Kind() != rpc.KindConflict || e.Data.Detail != DetailSourceChanged {
		t.Fatalf("Copy() = %v, want %s", err, DetailSourceChanged)
	}
	if _, ok := dst.get("x"); ok {
		t.Error("a changed source was written")
	}
}

func TestCopyIfAbsent(t *testing.T) {
	var d Dir
	defer d.Close()
	src, dst := newMem(map[string]string{"x": "new"}), newMem(map[string]string{"x": "old"})
	_, err := d.Copy(t.Context(), src, source.ObjectRef{Key: "x"}, source.ReadOptions{},
		dst, "x", source.WriteOptions{IfAbsent: true})
	if !errors.Is(err, source.ErrExists) {
		t.Fatalf("Copy() = %v, want ErrExists", err)
	}
	if v, _ := dst.get("x"); v != "old" {
		t.Errorf("destination = %q, want it kept", v)
	}
	if left := tempFiles(t, &d); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestCopyCanceled(t *testing.T) {
	var d Dir
	defer d.Close()
	ctx, cancel := context.WithCancel(t.Context())
	src, dst := newMem(map[string]string{"x": "data"}), newMem(nil)
	src.onDownload = cancel
	_, err := d.Copy(ctx, src, source.ObjectRef{Key: "x"}, source.ReadOptions{},
		dst, "x", source.WriteOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Copy() = %v, want canceled", err)
	}
	if left := tempFiles(t, &d); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestDirClose(t *testing.T) {
	var d Dir
	src, dst := newMem(map[string]string{"x": "data"}), newMem(nil)
	dst.uploadErr = errors.New("refused")
	if _, err := d.Copy(t.Context(), src, source.ObjectRef{Key: "x"}, source.ReadOptions{},
		dst, "x", source.WriteOptions{}); err == nil {
		t.Fatal("Copy() = nil error, want the upload's")
	}
	p := d.path
	if p == "" {
		t.Fatal("no temporary folder was made")
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("os.Stat(%s) = %v, want it removed", p, err)
	}
}
