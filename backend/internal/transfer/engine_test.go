package transfer

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// memObjects keeps objects in memory and records what the engine asked.
type memObjects struct {
	source.Objects

	mu        sync.Mutex
	data      map[string][]byte
	listErr   error
	existsErr error
	modTime   time.Time
	written   []source.WriteOptions
	read      []source.ReadOptions
	closes    int
	sentBytes int
}

func newMemObjects(keys ...string) *memObjects {
	o := &memObjects{data: make(map[string][]byte)}
	for _, k := range keys {
		o.data[k] = []byte("old")
	}
	return o
}

func (o *memObjects) List(_ context.Context, r source.ListRequest) (source.ObjectPage, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.listErr != nil {
		return source.ObjectPage{}, o.listErr
	}
	var page source.ObjectPage
	for k, v := range o.data {
		if strings.HasPrefix(k, r.Prefix) {
			page.Objects = append(page.Objects, source.Object{Key: k, Size: int64(len(v))})
		}
	}
	return page, nil
}

func (o *memObjects) Exists(_ context.Context, key string) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, ok := o.data[key]
	return ok, o.existsErr
}

func (o *memObjects) Head(_ context.Context, ref source.ObjectRef, ro source.ReadOptions) (source.ObjectInfo, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.read = append(o.read, ro)
	v, ok := o.data[ref.Key]
	if !ok {
		return source.ObjectInfo{}, rpc.Errorf(rpc.KindNotFound, "%s not found", ref.Key)
	}
	return source.ObjectInfo{Key: ref.Key, Size: int64(len(v))}, nil
}

func (o *memObjects) Upload(
	ctx context.Context, key string, src io.ReaderAt, size int64, m source.Meter, wo source.WriteOptions,
) (source.Written, error) {
	b, err := io.ReadAll(io.NewSectionReader(src, 0, size))
	if err != nil {
		return source.Written{}, err
	}
	if err := m.Sent(ctx, len(b)); err != nil {
		return source.Written{}, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.data[key] = b
	o.written = append(o.written, wo)
	o.sentBytes += len(b)
	return source.Written{ETag: "etag-" + key}, nil
}

func (o *memObjects) Download(
	_ context.Context, ref source.ObjectRef, w io.WriterAt, ro source.ReadOptions,
) (source.Downloaded, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.read = append(o.read, ro)
	if _, err := w.WriteAt(o.data[ref.Key], 0); err != nil {
		return source.Downloaded{}, err
	}
	return source.Downloaded{ModTime: o.modTime}, nil
}

func (o *memObjects) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closes++
	return nil
}

func (o *memObjects) keys() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var keys []string
	for k := range o.data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// pathObjects is memObjects with keys that are paths.
type pathObjects struct {
	*memObjects
}

// List takes the folder in any spelling, as a storage of paths does.
func (o *pathObjects) List(ctx context.Context, r source.ListRequest) (source.ObjectPage, error) {
	dir, err := source.CleanPath(r.Prefix)
	if err != nil {
		return source.ObjectPage{}, rpc.InvalidParamsf("%v", err)
	}
	r.Prefix = dir + "/"
	return o.memObjects.List(ctx, r)
}

func (*pathObjects) ValidateKey(key string) error {
	if p, err := source.CleanPath(key); err != nil || p == "" {
		return rpc.InvalidParamsf("key %q is not a file path", p)
	}
	return nil
}

func opener(objs source.Objects) func(context.Context) (source.Objects, error) {
	return func(context.Context) (source.Objects, error) { return objs, nil }
}

func writeLocal(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("os.MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
}

func viewKeys(items []View) []string {
	var keys []string
	for _, v := range items {
		keys = append(keys, v.Key)
	}
	return keys
}

// One upload stores the file with the request's key, its content type and
// time, counts what it sent and closes the storage after its last transfer.
func TestUploadStoresThroughObjects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local := filepath.Join(t.TempDir(), "a.txt")
		writeLocal(t, local, "hello")
		objs := newMemObjects()
		key := &source.CustomerKey{}
		var uploaded []string
		m := NewManager(nil)
		res, err := m.Upload(t.Context(), UploadRequest{
			ConnID: "c", Bucket: "b", Prefix: "up", LocalPath: local, Open: opener(objs),
			Addressing: source.AddressingBuckets, Write: source.WriteOptions{CustomerKey: key},
			Uploaded: func(key string, w source.Written) { uploaded = append(uploaded, key+" "+w.ETag) },
		})
		if err != nil {
			t.Fatalf("Upload(): %v", err)
		}
		synctest.Wait()
		v := m.List()[0]
		if v.State != StateDone || v.Key != "up/a.txt" || v.Bytes != 5 || len(res.Items) != 1 {
			t.Errorf("Upload() = %+v, then %+v, want up/a.txt done with 5 bytes", res, v)
		}
		if diff := cmp.Diff([]string{"up/a.txt etag-up/a.txt"}, uploaded); diff != "" {
			t.Errorf("Uploaded mismatch (-want +got):\n%s", diff)
		}
		st, _ := os.Stat(local)
		w := objs.written[0]
		if !w.IfAbsent || w.CustomerKey != key || w.ContentType != "text/plain; charset=utf-8" || !w.ModTime.Equal(st.ModTime()) {
			t.Errorf("Upload() wrote with %+v, want the request's key, text/plain and the file's time", w)
		}
		if objs.sentBytes != 5 || objs.closes != 1 {
			t.Errorf("Upload() sent %d bytes and closed the storage %d times, want 5 and 1",
				objs.sentBytes, objs.closes)
		}
	})
}

func TestUploadConflictPolicies(t *testing.T) {
	tests := []struct {
		name          string
		givePolicy    string
		wantItems     []string
		wantConflicts []string
	}{
		{"ask", "", nil, []string{"up/photos/a.jpg"}},
		{"skip", "skip", []string{"up/photos/b.jpg"}, []string{"up/photos/a.jpg"}},
		{"replace", "replace", []string{"up/photos/a.jpg", "up/photos/b.jpg"}, []string{"up/photos/a.jpg"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), "photos")
				writeLocal(t, filepath.Join(dir, "a.jpg"), "a")
				writeLocal(t, filepath.Join(dir, "b.jpg"), "b")
				objs := newMemObjects("up/photos/a.jpg", "other/a.jpg")
				m := NewManager(nil)
				res, err := m.Upload(t.Context(), UploadRequest{
					ConnID: "c", Bucket: "b", Prefix: "up/", LocalPath: dir, Open: opener(objs),
					Addressing: source.AddressingBuckets, OnConflict: tt.givePolicy,
				})
				if err != nil {
					t.Fatalf("Upload(): %v", err)
				}
				synctest.Wait()
				if diff := cmp.Diff(tt.wantItems, viewKeys(res.Items)); diff != "" {
					t.Errorf("Upload() items mismatch (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(tt.wantConflicts, res.Conflicts); diff != "" {
					t.Errorf("Upload() conflicts mismatch (-want +got):\n%s", diff)
				}
				if objs.closes != 1 {
					t.Errorf("Upload() closed the storage %d times, want 1", objs.closes)
				}
			})
		})
	}
}

// Looking for existing keys fails differently by addressing: a missing
// folder holds nothing on a storage with paths. Refused checks fail closed.
func TestUploadExistingByAddressing(t *testing.T) {
	notFound := rpc.Errorf(rpc.KindNotFound, "folder not found")
	denied := rpc.Errorf(rpc.KindAccessDenied, "denied")
	tests := []struct {
		name           string
		giveAddressing source.Addressing
		giveFolder     bool
		giveListErr    error
		giveExistsErr  error
		wantErr        string
	}{
		{name: "paths, a missing folder", giveAddressing: source.AddressingPaths, giveFolder: true,
			giveListErr: notFound},
		{name: "buckets, a listing not found", giveAddressing: source.AddressingBuckets, giveFolder: true,
			giveListErr: notFound, wantErr: "folder not found"},
		{name: "buckets, a listing denied", giveAddressing: source.AddressingBuckets, giveFolder: true,
			giveListErr: denied, wantErr: "denied"},
		{name: "paths, a listing denied", giveAddressing: source.AddressingPaths, giveFolder: true,
			giveListErr: denied, wantErr: "denied"},
		{name: "buckets, a file denied", giveAddressing: source.AddressingBuckets, giveExistsErr: denied, wantErr: "denied"},
		{name: "paths, a file denied", giveAddressing: source.AddressingPaths, giveExistsErr: denied,
			wantErr: "denied"},
		{name: "paths, a file not found", giveAddressing: source.AddressingPaths, giveExistsErr: notFound,
			wantErr: "folder not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				local := filepath.Join(t.TempDir(), "photos")
				writeLocal(t, filepath.Join(local, "a.jpg"), "a")
				if !tt.giveFolder {
					local = filepath.Join(local, "a.jpg")
				}
				objs := &pathObjects{memObjects: newMemObjects()}
				objs.listErr, objs.existsErr = tt.giveListErr, tt.giveExistsErr
				m := NewManager(nil)
				res, err := m.Upload(t.Context(), UploadRequest{
					ConnID: "c", LocalPath: local, Open: opener(objs), Addressing: tt.giveAddressing,
				})
				synctest.Wait()
				if tt.wantErr != "" {
					if err == nil || rpc.AsError(err).Message != tt.wantErr || len(res.Items) != 0 {
						t.Errorf("Upload() = %+v, %v, want the error %q", res, err, tt.wantErr)
					}
					if objs.closes != 1 {
						t.Errorf("Upload() closed the storage %d times, want 1", objs.closes)
					}
					return
				}
				if err != nil || len(res.Items) != 1 {
					t.Errorf("Upload() = %+v, %v, want one transfer", res, err)
				}
			})
		})
	}
}

// With paths, every key is checked and cleaned: the transfers, the conflicts
// and what is stored use the clean path.
func TestUploadCleansPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "docs")
		writeLocal(t, filepath.Join(dir, "a.txt"), "a")
		writeLocal(t, filepath.Join(dir, "sub", "b.txt"), "b")
		objs := &pathObjects{memObjects: newMemObjects("x/docs/a.txt")}
		m := NewManager(nil)
		res, err := m.Upload(t.Context(), UploadRequest{
			ConnID: "c", Prefix: "x//./", LocalPath: dir, Open: opener(objs),
			Addressing: source.AddressingPaths, OnConflict: "replace",
		})
		if err != nil {
			t.Fatalf("Upload(): %v", err)
		}
		synctest.Wait()
		want := []string{"x/docs/a.txt", "x/docs/sub/b.txt"}
		if diff := cmp.Diff(want, viewKeys(res.Items)); diff != "" {
			t.Errorf("Upload() items mismatch (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"x/docs/a.txt"}, res.Conflicts); diff != "" {
			t.Errorf("Upload() conflicts mismatch (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(want, objs.keys()); diff != "" {
			t.Errorf("stored keys mismatch (-want +got):\n%s", diff)
		}

		_, err = m.Upload(t.Context(), UploadRequest{
			ConnID: "c", Prefix: "../", LocalPath: dir, Open: opener(objs), Addressing: source.AddressingPaths,
		})
		if rpc.AsError(err).Kind() != rpc.KindInvalidParams {
			t.Errorf("Upload(outside the root) = %v, want invalidParams", err)
		}
	})
}

func TestUploadRefusesWhatDoesNotOpen(t *testing.T) {
	local := filepath.Join(t.TempDir(), "a.txt")
	writeLocal(t, local, "a")
	m := NewManager(nil)
	errNoBuckets := rpc.InvalidParamsf("the connection has no buckets")
	res, err := m.Upload(t.Context(), UploadRequest{ConnID: "c", LocalPath: local,
		Open: func(context.Context) (source.Objects, error) { return nil, errNoBuckets }})
	if err != errNoBuckets || len(res.Items) != 0 || len(m.List()) != 0 {
		t.Errorf("Upload() = %+v, %v, want %v and nothing queued", res, err, errNoBuckets)
	}
}

// A download reads with the request's options, tells what the HEAD showed,
// keeps the time the storage reports and closes the storage after it.
func TestDownloadThroughObjects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folder := t.TempDir()
		objs := newMemObjects()
		objs.data["dir/report.pdf"] = []byte("pdf")
		objs.modTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		key := &source.CustomerKey{}
		var found []string
		m := NewManager(nil)
		v, err := m.Download(t.Context(), DownloadRequest{
			ConnID: "c", Bucket: "b", Key: "dir/report.pdf", Folder: folder, Open: opener(objs),
			Read:  source.ReadOptions{CustomerKey: key},
			Found: func(info source.ObjectInfo) { found = append(found, info.Key) },
		})
		if err != nil {
			t.Fatalf("Download(): %v", err)
		}
		synctest.Wait()
		dst := filepath.Join(folder, "report.pdf")
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, []byte("pdf")) || v.LocalPath != dst {
			t.Fatalf("Download() wrote %q (%v) to %s, want pdf in %s", got, err, v.LocalPath, dst)
		}
		if st, _ := os.Stat(dst); !st.ModTime().Equal(objs.modTime) {
			t.Errorf("Download() left the time %v, want %v", st.ModTime(), objs.modTime)
		}
		if len(objs.read) != 2 || objs.read[0].CustomerKey != key || objs.read[1].CustomerKey != key {
			t.Errorf("Download() read with %+v, want the request's key for the HEAD and the download", objs.read)
		}
		if diff := cmp.Diff([]string{"dir/report.pdf"}, found); diff != "" {
			t.Errorf("Found mismatch (-want +got):\n%s", diff)
		}
		if objs.closes != 1 || m.List()[0].State != StateDone {
			t.Errorf("Download() closed the storage %d times, state %s; want 1, done",
				objs.closes, m.List()[0].State)
		}

		_, err = m.Download(t.Context(), DownloadRequest{
			ConnID: "c", Bucket: "b", Key: "missing.pdf", Folder: folder, Open: opener(objs),
		})
		if rpc.AsError(err).Kind() != rpc.KindNotFound || objs.closes != 2 {
			t.Errorf("Download(missing) = %v after %d closes, want notFound and 2", err, objs.closes)
		}
	})
}

// An error of finishing a download that is no rpc error keeps the kind the
// transfers have always given it.
func TestFinishClassifiesOtherErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(nil)
		j := m.add(View{Kind: KindDownload}, nil)
		m.start(j, func(context.Context) error { return &os.PathError{Op: "close", Path: "x", Err: os.ErrClosed} })
		synctest.Wait()
		if e := j.view().Error; e == nil || e.Kind() != rpc.KindInternal || e.Message != "close x: file already closed" {
			t.Errorf("view().Error = %+v, want internal: close x: file already closed", e)
		}
	})
}

// A transfer says whether it is active or ended; clearing forgets the ended
// ones and answers with the rest.
func TestClearFinishedAnswersWithTheRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(nil)
		done := m.add(View{Kind: KindUpload, Key: "done"}, nil)
		m.start(done, func(context.Context) error { return nil })
		release := make(chan struct{})
		running := m.add(View{Kind: KindUpload, Key: "running"}, nil)
		m.start(running, func(ctx context.Context) error {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		})
		synctest.Wait()
		if v := done.view(); v.Active || !v.Ended {
			t.Errorf("view() of a done transfer = %+v, want ended", v)
		}
		if v := running.view(); !v.Active || v.Ended {
			t.Errorf("view() of a running transfer = %+v, want active", v)
		}
		left := m.ClearFinished()
		if len(left) != 1 || left[0].Key != "running" || !left[0].Active {
			t.Errorf("ClearFinished() = %+v, want only the running transfer", left)
		}
		close(release)
		synctest.Wait()
		if left := m.ClearFinished(); len(left) != 0 {
			t.Errorf("ClearFinished() after the last ended = %+v, want none", left)
		}
	})
}

// Two local paths of a batch that would be stored under one key (or a folder
// over a file) are a collision inside the batch, whatever the policy: none of
// them is uploaded and no existing key is claimed; the rest goes on.
func TestUploadBatchCollisions(t *testing.T) {
	type collision struct {
		key   string
		paths []string
	}
	for _, policy := range []string{"ask", "skip", "replace"} {
		t.Run(policy, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				local := t.TempDir()
				var (
					first  = filepath.Join(local, "first", "f")
					second = filepath.Join(local, "second", "f")
					file   = filepath.Join(local, "a", "x")
					folder = filepath.Join(local, "b", "x")
					merged = []string{filepath.Join(local, "c", "d"), filepath.Join(local, "e", "d")}
					other  = filepath.Join(local, "other")
				)
				writeLocal(t, first, "first")
				writeLocal(t, second, "second")
				writeLocal(t, file, "file")
				writeLocal(t, filepath.Join(folder, "in"), "in folder")
				writeLocal(t, filepath.Join(merged[0], "one"), "one")
				writeLocal(t, filepath.Join(merged[1], "two"), "two")
				writeLocal(t, other, "other")
				objs := newMemObjects()
				m := NewManager(nil)
				paths := []string{first, file, other, second, folder, merged[0], merged[1]}
				res, err := m.UploadBatch(t.Context(), UploadRequest{Open: opener(objs), Prefix: "up", OnConflict: policy}, paths)
				synctest.Wait()
				if err != nil {
					t.Fatalf("UploadBatch(): %v", err)
				}
				got := make(map[string]collision)
				for _, e := range res.Errors {
					if e.Error.Data.Detail != DetailBatchCollision {
						t.Errorf("error of %s = %v, want %s", e.LocalPath, e.Error, DetailBatchCollision)
						continue
					}
					p := e.Error.Data.Params
					got[e.LocalPath] = collision{key: p["key"].(string), paths: p["paths"].([]string)}
				}
				names := []collision{{"up/f", []string{first, second}}, {"up/x", []string{file, folder}}}
				want := map[string]collision{first: names[0], second: names[0], file: names[1], folder: names[1]}
				if diff := cmp.Diff(want, got, cmp.AllowUnexported(collision{})); diff != "" {
					t.Errorf("collisions mismatch (-want +got):\n%s", diff)
				}
				if len(res.Conflicts) != 0 || len(res.ConflictPaths) != 0 {
					t.Errorf("conflicts = %v, paths %v; want none: nothing exists", res.Conflicts, res.ConflictPaths)
				}
				if want := []string{"up/d/one", "up/d/two", "up/other"}; !slices.Equal(objs.keys(), want) {
					t.Errorf("stored %v, want %v", objs.keys(), want)
				}
				if objs.closes != len(paths) {
					t.Errorf("closed %d of %d storage handles", objs.closes, len(paths))
				}
			})
		})
	}
}

type lacksExclusiveWrite struct{ *memObjects }

func (*lacksExclusiveWrite) CheckUploadIfAbsent(context.Context, int64) error {
	return rpc.Errorf(rpc.KindNotImplemented, "no conditional publication")
}

func TestUploadRequiresExplicitReplace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local := filepath.Join(t.TempDir(), "file")
		writeLocal(t, local, "new")
		objs := &lacksExclusiveWrite{newMemObjects()}
		m := NewManager(nil)
		r := UploadRequest{Addressing: source.AddressingPaths, Open: opener(objs)}
		res, err := m.UploadBatch(t.Context(), r, []string{local})
		if err != nil || !res.RequiresReplace || len(res.Items) != 0 || len(res.Conflicts) != 0 || !slices.Equal(res.ConflictPaths, []string{local}) {
			t.Fatalf("ask on an empty destination: %+v, %v", res, err)
		}
		r.LocalPath = local
		r.OnConflict = "skip"
		if _, err := m.Upload(t.Context(), r); err == nil || rpc.AsError(err).Kind() != rpc.KindNotImplemented {
			t.Fatalf("skip: %v", err)
		}
		if len(objs.keys()) != 0 {
			t.Fatalf("files published before consent: %v", objs.keys())
		}
		r.OnConflict = "replace"
		if _, err := m.Upload(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := string(objs.data["file"]); got != "new" {
			t.Fatalf("published %q", got)
		}
	})
}

// refusingObjects refuses every write, as a bucket being emptied does.
type refusingObjects struct {
	*memObjects

	checks int
}

func (o *refusingObjects) CheckWrites(context.Context) error {
	o.checks++
	return &source.WritesRefusedError{Err: rpc.Errorf(rpc.KindConflict, "emptied").WithDetail("emptying")}
}

func TestUploadRefusedByTheStorage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local := t.TempDir()
		paths := []string{filepath.Join(local, "a"), filepath.Join(local, "b")}
		writeLocal(t, paths[0], "a")
		writeLocal(t, paths[1], "b")
		objs := &refusingObjects{memObjects: newMemObjects()}
		m := NewManager(nil)
		r := UploadRequest{Open: opener(objs), Prefix: "up", LocalPath: paths[0]}
		if _, err := m.Upload(t.Context(), r); rpc.AsError(err).Data.Detail != "emptying" {
			t.Errorf("Upload() = %v, want the refusal of the storage", err)
		}
		res, err := m.UploadBatch(t.Context(), r, paths)
		if err != nil || len(res.Items) != 0 || len(res.Errors) != 2 ||
			res.Errors[0].Error.Data.Detail != "emptying" {
			t.Errorf("UploadBatch() = %+v, %v; want both paths refused", res, err)
		}
		synctest.Wait()
		if len(objs.keys()) != 0 || len(m.List()) != 0 || objs.checks != 3 {
			t.Errorf("stored %v, transfers %v after %d checks; want nothing after 3",
				objs.keys(), m.List(), objs.checks)
		}
	})
}
