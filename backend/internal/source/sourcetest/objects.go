package sourcetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// NewObjects opens an Objects with nothing in it (a new bucket, a new
// folder as the root).
type NewObjects func(t *testing.T) source.Objects

// ObjectsOption tells RunObjects how the storage differs from literal keys
// in pages, the contract of kinds with buckets.
type ObjectsOption interface {
	applyObjects(*objectsOptions)
}

type objectsOptions struct {
	noReplace     bool
	emptyDirsOnly bool
	singlePage    bool
	pathKeys      bool
	leftovers     func(t *testing.T, o source.Objects) []string
}

type singlePageOption struct{}

func (singlePageOption) applyObjects(o *objectsOptions) { o.singlePage = true }

// WithSinglePage is a storage that lists a folder in one page whatever the
// page size: the listing has no token.
func WithSinglePage() ObjectsOption { return singlePageOption{} }

type pathKeysOption struct{}

func (pathKeysOption) applyObjects(o *objectsOptions) { o.pathKeys = true }

// WithPathKeys is a storage whose keys are paths: "/" separates folders,
// empty and "." elements are dropped and ".." is refused, so keys such as
// "a//b" cannot be kept literally; "\" is part of a name. The checks of literal keys give way to
// the ones of paths, which need a source.KeyValidator.
func WithPathKeys() ObjectsOption { return pathKeysOption{} }

type leftoversOption func(t *testing.T, o source.Objects) []string

func (f leftoversOption) applyObjects(o *objectsOptions) { o.leftovers = f }

// WithLeftovers lists what the storage keeps of unfinished uploads besides
// its objects (S3: multipart uploads): after a canceled upload it must be
// nothing.
func WithLeftovers(fn func(t *testing.T, o source.Objects) []string) ObjectsOption {
	return leftoversOption(fn)
}

// RunObjects runs the contract checks of source.Objects, each on an Objects
// from newObjects. The optional interfaces (ObjectCopier, Mover, Exister) are
// checked where the Objects has them, else reported as skipped.
func RunObjects(t *testing.T, newObjects NewObjects, opts ...ObjectsOption) {
	var o objectsOptions
	for _, opt := range opts {
		opt.applyObjects(&o)
	}
	tests := []struct {
		name string
		run  func(t *testing.T, objs source.Objects)
	}{
		{name: "EmptyList", run: testEmptyList},
		{name: "UploadDownload", run: testUploadDownload},
		{name: "EmptyObject", run: testEmptyObject},
		{name: "LargeObject", run: testLargeObject},
		{name: "Overwrite", run: o.testObjectOverwrite},
		{name: "Head", run: testHead},
		{name: "NotFound", run: testObjectNotFound},
		{name: "Delimiter", run: testDelimiter},
		{name: "FolderMarker", run: o.testFolderMarker},
		{name: "Pagination", run: o.testPagination},
		{name: "Order", run: testOrder},
		{name: "SearchPrefix", run: testSearchPrefix},
		{name: "LiteralKeys", run: o.testLiteralKeys},
		{name: "PathKeys", run: o.testPathKeys},
		{name: "DeleteKeys", run: testDeleteKeys},
		{name: "DeletePrefixes", run: o.testDeletePrefixes},
		{name: "CanceledUpload", run: o.testCanceledUpload},
		{name: "CanceledOverwrite", run: o.testCanceledOverwrite},
		{name: "ConcurrentUploads", run: testConcurrentUploads},
		{name: "Exists", run: testExists},
		{name: "Copy", run: testObjectCopy},
		{name: "Move", run: o.testMove},
		{name: "DeleteCopied", run: testDeleteCopied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs := newObjects(t)
			t.Cleanup(func() {
				if err := objs.Close(); err != nil {
					t.Errorf("Close() = %v", err)
				}
			})
			tt.run(t, objs)
		})
	}
}

// pattern is size bytes that differ by seed, generated as they are read.
type pattern struct {
	size int64
	seed byte
}

func (p pattern) ReadAt(b []byte, off int64) (int, error) {
	if off >= p.size {
		return 0, io.EOF
	}
	n := min(int64(len(b)), p.size-off)
	for i := range n {
		x := off + i
		b[i] = byte(x) ^ byte(x>>9) ^ p.seed
	}
	if n < int64(len(b)) {
		return int(n), io.EOF
	}
	return int(n), nil
}

func (p pattern) bytes() []byte {
	b := make([]byte, p.size)
	_, _ = p.ReadAt(b, 0)
	return b
}

// buffer is an io.WriterAt in memory that takes parallel writes.
type buffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *buffer) WriteAt(p []byte, off int64) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if end := off + int64(len(p)); end > int64(len(b.buf)) {
		b.buf = append(b.buf, make([]byte, end-int64(len(b.buf)))...)
	}
	copy(b.buf[off:], p)
	return len(p), nil
}

// meter counts what an upload sent; stop, when set, is called once the
// count reaches after.
type meter struct {
	mu    sync.Mutex
	sent  int64
	after int64
	stop  func()
}

func (m *meter) Sent(ctx context.Context, n int) error {
	m.mu.Lock()
	m.sent += int64(n)
	stop := m.stop != nil && m.sent >= m.after
	if stop {
		m.stop()
		m.stop = nil
	}
	m.mu.Unlock()
	return ctx.Err()
}

func (m *meter) total() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sent
}

func upload(t *testing.T, objs source.Objects, key string, data []byte) {
	t.Helper()
	_, err := objs.Upload(ctx(t), key, bytes.NewReader(data), int64(len(data)), nil, source.WriteOptions{})
	if err != nil {
		t.Fatalf("Upload(%q) = %v", key, err)
	}
}

func download(t *testing.T, objs source.Objects, key string) []byte {
	t.Helper()
	var b buffer
	if _, err := objs.Download(ctx(t), source.ObjectRef{Key: key}, &b, source.ReadOptions{}); err != nil {
		t.Fatalf("Download(%q) = %v", key, err)
	}
	return b.buf
}

func wantContent(t *testing.T, objs source.Objects, key string, want []byte) {
	t.Helper()
	got := download(t, objs, key)
	if !bytes.Equal(got, want) {
		t.Errorf("Download(%q) = %d bytes (sha256 %x), want %d bytes (sha256 %x)",
			key, len(got), sha256.Sum256(got), len(want), sha256.Sum256(want))
	}
}

func list(t *testing.T, objs source.Objects, r source.ListRequest) source.ObjectPage {
	t.Helper()
	page, err := objs.List(ctx(t), r)
	if err != nil {
		t.Fatalf("List(%+v) = %v", r, err)
	}
	return page
}

func keysOf(page source.ObjectPage) []string {
	keys := make([]string, 0, len(page.Objects))
	for _, o := range page.Objects {
		keys = append(keys, o.Key)
	}
	slices.Sort(keys)
	return keys
}

func wantListing(t *testing.T, objs source.Objects, prefix string, wantPrefixes, wantKeys []string) {
	t.Helper()
	page := list(t, objs, source.ListRequest{Prefix: prefix})
	prefixes := slices.Sorted(slices.Values(page.Prefixes))
	if !slices.Equal(prefixes, wantPrefixes) || !slices.Equal(keysOf(page), wantKeys) {
		t.Errorf("List(%q) = prefixes %q, keys %q, want prefixes %q, keys %q",
			prefix, prefixes, keysOf(page), wantPrefixes, wantKeys)
	}
}

func wantAll(t *testing.T, objs source.Objects, want ...string) {
	t.Helper()
	got := keysOf(list(t, objs, source.ListRequest{Recursive: true}))
	if want == nil {
		want = []string{}
	}
	if !slices.Equal(got, want) {
		t.Errorf("List(recursive) = %q, want %q", got, want)
	}
}

// kindOf is the rpc error kind of err, or notFound for source.ErrNotFound.
func kindOf(err error) string {
	if errors.Is(err, source.ErrNotFound) {
		return rpc.KindNotFound
	}
	return rpc.AsError(err).Kind()
}

func testEmptyList(t *testing.T, objs source.Objects) {
	page := list(t, objs, source.ListRequest{})
	if page.Prefixes == nil || page.Objects == nil || len(page.Prefixes)+len(page.Objects) != 0 ||
		page.NextToken != "" {
		t.Errorf("List(\"\") of an empty storage = %#v, want empty, non-nil lists and no token", page)
	}
}

func testUploadDownload(t *testing.T, objs source.Objects) {
	p := pattern{size: 300 << 10, seed: 1}
	var m meter
	_, err := objs.Upload(ctx(t), "data/one.bin", p, p.size, &m, source.WriteOptions{ContentType: "application/octet-stream"})
	if err != nil {
		t.Fatalf("Upload(data/one.bin) = %v", err)
	}
	if m.total() < p.size {
		t.Errorf("Upload(data/one.bin) of %d bytes counted %d sent", p.size, m.total())
	}
	wantContent(t, objs, "data/one.bin", p.bytes())
}

func testEmptyObject(t *testing.T, objs source.Objects) {
	upload(t, objs, "empty", nil)
	wantContent(t, objs, "empty", []byte{})
	wantAll(t, objs, "empty")
}

// testLargeObject moves an object larger than the parts of S3 transfers
// (16 MiB): a multipart upload and a ranged download.
func testLargeObject(t *testing.T, objs source.Objects) {
	p := pattern{size: 17 << 20, seed: 2}
	var m meter
	if _, err := objs.Upload(ctx(t), "large.bin", p, p.size, &m, source.WriteOptions{}); err != nil {
		t.Fatalf("Upload(large.bin) = %v", err)
	}
	if m.total() < p.size {
		t.Errorf("Upload(large.bin) of %d bytes counted %d sent", p.size, m.total())
	}
	wantContent(t, objs, "large.bin", p.bytes())
}

func (o objectsOptions) testObjectOverwrite(t *testing.T, objs source.Objects) {
	upload(t, objs, "f.txt", []byte("first, longer content"))
	if o.noReplace {
		_, err := objs.Upload(ctx(t), "f.txt", strings.NewReader("second"), 6, nil, source.WriteOptions{})
		if err == nil || rpc.AsError(err).Kind() != rpc.KindAccessDenied {
			t.Fatalf("replace = %v", err)
		}
		wantContent(t, objs, "f.txt", []byte("first, longer content"))
		return
	}
	upload(t, objs, "f.txt", []byte("second"))
	wantContent(t, objs, "f.txt", []byte("second"))
}

func testHead(t *testing.T, objs source.Objects) {
	upload(t, objs, "dir/h.txt", []byte("12345"))
	info, err := objs.Head(ctx(t), source.ObjectRef{Key: "dir/h.txt"}, source.ReadOptions{})
	if err != nil {
		t.Fatalf("Head(dir/h.txt) = %v", err)
	}
	if info.Key != "dir/h.txt" || info.Size != 5 || info.Metadata == nil {
		t.Errorf("Head(dir/h.txt) = %+v, want key dir/h.txt, size 5 and non-nil metadata", info)
	}
	page := list(t, objs, source.ListRequest{Prefix: "dir/"})
	if len(page.Objects) != 1 || page.Objects[0].Size != 5 {
		t.Errorf("List(dir/) = %+v, want dir/h.txt with size 5", page.Objects)
	}
}

func testObjectNotFound(t *testing.T, objs source.Objects) {
	_, err := objs.Head(ctx(t), source.ObjectRef{Key: "missing.txt"}, source.ReadOptions{})
	if kindOf(err) != rpc.KindNotFound {
		t.Errorf("Head(missing.txt) = %v, want not found", err)
	}
	var b buffer
	_, err = objs.Download(ctx(t), source.ObjectRef{Key: "missing.txt"}, &b, source.ReadOptions{})
	if kindOf(err) != rpc.KindNotFound {
		t.Errorf("Download(missing.txt) = %v, want not found", err)
	}
}

func testDelimiter(t *testing.T, objs source.Objects) {
	for _, k := range []string{"a.txt", "dir/b.txt", "dir/sub/c.txt"} {
		upload(t, objs, k, []byte(k))
	}
	wantListing(t, objs, "", []string{"dir/"}, []string{"a.txt"})
	wantListing(t, objs, "dir/", []string{"dir/sub/"}, []string{"dir/b.txt"})
	wantListing(t, objs, "dir/sub/", []string{}, []string{"dir/sub/c.txt"})
	page := list(t, objs, source.ListRequest{Prefix: "dir/", Recursive: true})
	want := []string{"dir/b.txt", "dir/sub/c.txt"}
	if len(page.Prefixes) != 0 || !slices.Equal(keysOf(page), want) {
		t.Errorf("List(dir/, recursive) = prefixes %q, keys %q, want no prefixes, keys %q",
			page.Prefixes, keysOf(page), want)
	}
}

// testFolderMarker creates folders, which a listing of their parent shows
// and a listing of their own does not.
func (o objectsOptions) testFolderMarker(t *testing.T, objs source.Objects) {
	for prefix, want := range map[string]string{"f/": "f/", "g": "g/", "f/sub/": "f/sub/"} {
		got, _, err := objs.CreateFolder(ctx(t), prefix, source.WriteOptions{})
		if err != nil || got != want {
			t.Fatalf("CreateFolder(%q) = %q, %v, want %q", prefix, got, err, want)
		}
	}
	wantListing(t, objs, "", []string{"f/", "g/"}, []string{})
	wantListing(t, objs, "g/", []string{}, []string{})
	wantListing(t, objs, "f/", []string{"f/sub/"}, []string{})
	if o.emptyDirsOnly {
		if res, err := objs.Delete(ctx(t), nil, []string{"f/sub/"}, nil); err != nil || len(res.Errors) != 0 {
			t.Fatalf("delete empty folder: %+v, %v", res, err)
		}
	}
	res, err := objs.Delete(ctx(t), nil, []string{"f/", "g/"}, nil)
	if err != nil || len(res.Errors) != 0 {
		t.Fatalf("Delete(f/, g/) = %+v, %v", res, err)
	}
	wantListing(t, objs, "", []string{}, []string{})
}

func (o objectsOptions) testPagination(t *testing.T, objs source.Objects) {
	var want []string
	for i := range 7 {
		k := fmt.Sprintf("p/%d.txt", i)
		upload(t, objs, k, []byte(k))
		want = append(want, k)
	}
	var (
		got   []string
		pages int
	)
	req := source.ListRequest{Prefix: "p/", PageSize: 3}
	for {
		page := list(t, objs, req)
		pages++
		if !o.singlePage && len(page.Objects) > 3 {
			t.Errorf("List(p/, page size 3) page %d has %d objects", pages, len(page.Objects))
		}
		got = append(got, keysOf(page)...)
		if page.NextToken == "" || pages > 10 {
			break
		}
		req.Token = page.NextToken
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("List(p/) over all pages = %q, want each of %q once", got, want)
	}
	switch {
	case o.singlePage && pages != 1:
		t.Errorf("List(p/, page size 3) took %d pages, want 1 (WithSinglePage)", pages)
	case !o.singlePage && pages < 3:
		t.Errorf("List(p/, page size 3) took %d pages, want 3", pages)
	}
}

// testOrder lists folders and objects by key across the pages, whatever
// order they were written in (source.ObjectPage).
func testOrder(t *testing.T, objs source.Objects) {
	for _, k := range []string{"o/b.txt", "o/z/1", "o/a.txt", "o/m/1", "o/c.txt", "o/b/1", "o/a/1"} {
		upload(t, objs, k, []byte(k))
	}
	var prefixes, keys []string
	req := source.ListRequest{Prefix: "o/", PageSize: 2}
	for pages := 0; pages < 10; pages++ {
		page := list(t, objs, req)
		prefixes = append(prefixes, page.Prefixes...)
		for _, obj := range page.Objects {
			keys = append(keys, obj.Key)
		}
		if page.NextToken == "" {
			break
		}
		req.Token = page.NextToken
	}
	wantPrefixes := []string{"o/a/", "o/b/", "o/m/", "o/z/"}
	wantKeys := []string{"o/a.txt", "o/b.txt", "o/c.txt"}
	if !slices.Equal(prefixes, wantPrefixes) || !slices.Equal(keys, wantKeys) {
		t.Errorf("List(o/) over all pages = prefixes %q, keys %q, want in key order %q, %q",
			prefixes, keys, wantPrefixes, wantKeys)
	}
}

// testSearchPrefix lists recursively under a prefix that is not a folder:
// every key that begins with it, at any depth, by key across the pages, with
// case kept (object.list with search). A missing folder holds no keys.
func testSearchPrefix(t *testing.T, objs source.Objects) {
	for _, k := range []string{"s/report.txt", "s/rep/x.txt", "s/repo/deep/y.txt", "s/Rest.txt",
		"s/other.txt", "s/dir/rep 1.txt", "s/dir/рапорт.txt", "s/dir/r.txt"} {
		upload(t, objs, k, []byte(k))
	}
	for prefix, want := range map[string][]string{
		"s/rep":          {"s/rep/x.txt", "s/repo/deep/y.txt", "s/report.txt"},
		"s/re":           {"s/rep/x.txt", "s/repo/deep/y.txt", "s/report.txt"},
		"s/R":            {"s/Rest.txt"},
		"s/dir/rep ":     {"s/dir/rep 1.txt"},
		"s/dir/ра":       {"s/dir/рапорт.txt"},
		"s/report.txt":   {"s/report.txt"},
		"s/x":            {},
		"s/none/x":       {},
		"s/report.txt/x": {},
	} {
		var keys []string
		req := source.ListRequest{Prefix: prefix, Recursive: true, PageSize: 2}
		for pages := 0; pages < 10; pages++ {
			page := list(t, objs, req)
			if len(page.Prefixes) != 0 {
				t.Errorf("List(%q, recursive) prefixes = %q, want none", prefix, page.Prefixes)
			}
			for _, obj := range page.Objects {
				keys = append(keys, obj.Key)
			}
			if page.NextToken == "" {
				break
			}
			req.Token = page.NextToken
		}
		if keys == nil {
			keys = []string{}
		}
		if !slices.Equal(keys, want) {
			t.Errorf("List(%q, recursive) over all pages = %q, want in key order %q", prefix, keys, want)
		}
	}
}

// testLiteralKeys keeps keys byte for byte that a path would change: "\"
// is no separator, trailing spaces stay. ("a//b" and "./x" are literal keys
// too, but MinIO refuses them.)
func (o objectsOptions) testLiteralKeys(t *testing.T, objs source.Objects) {
	if o.pathKeys {
		t.Skip("the keys are paths (WithPathKeys)")
	}
	keys := []string{`a\b`, "sp ", `f\g/in.txt`, "k /in.txt"}
	for _, k := range keys {
		upload(t, objs, k, []byte(k))
	}
	wantAll(t, objs, slices.Sorted(slices.Values(keys))...)
	wantListing(t, objs, "", []string{`f\g/`, "k /"}, []string{`a\b`, "sp "})
	wantListing(t, objs, `f\g/`, []string{}, []string{`f\g/in.txt`})
	for _, k := range keys {
		info, err := objs.Head(ctx(t), source.ObjectRef{Key: k}, source.ReadOptions{})
		if err != nil || info.Key != k {
			t.Errorf("Head(%q) = %+v, %v, want the key as it is", k, info, err)
		}
		wantContent(t, objs, k, []byte(k))
	}
	res, err := objs.Delete(ctx(t), keys, nil, nil)
	if err != nil || res.Deleted != len(keys) {
		t.Errorf("Delete(%q) = %+v, %v, want %d deleted", keys, res, err, len(keys))
	}
	wantAll(t, objs)
}

// testPathKeys checks the rules of path keys: no length limit of their own,
// ".." refused, "\" a separator.
func (o objectsOptions) testPathKeys(t *testing.T, objs source.Objects) {
	if !o.pathKeys {
		t.Skip("the keys are literal (no WithPathKeys)")
	}
	v, ok := objs.(source.KeyValidator)
	if !ok {
		t.Fatalf("%T is no source.KeyValidator", objs)
	}
	for _, k := range []string{"a/b.txt", strings.Repeat("folder/", 200) + "f"} {
		if err := v.ValidateKey(k); err != nil {
			t.Errorf("ValidateKey(%.40q...) = %v, want nil", k, err)
		}
	}
	for _, k := range []string{"", "/", "../x", "a/../../x"} {
		if err := v.ValidateKey(k); err == nil {
			t.Errorf("ValidateKey(%q) = nil, want an error", k)
		}
	}
	// "\" is a character of a name, as servers list it: the key a listing
	// gives reaches that file, not the one in the folder of the same name.
	upload(t, objs, "x/y.txt", []byte("nested"))
	upload(t, objs, `x\y.txt`, []byte("literal"))
	upload(t, objs, `d\e/f`, []byte("in"))
	wantListing(t, objs, "", []string{`d\e/`, "x/"}, []string{`x\y.txt`})
	wantListing(t, objs, `d\e/`, []string{}, []string{`d\e/f`})
	wantContent(t, objs, `x\y.txt`, []byte("literal"))
	if info, err := objs.Head(ctx(t), source.ObjectRef{Key: `x\y.txt`}, source.ReadOptions{}); err != nil ||
		info.Key != `x\y.txt` || info.Size != int64(len("literal")) {
		t.Errorf(`Head(x\y.txt) = %+v, %v, want that file`, info, err)
	}
	res, err := objs.Delete(ctx(t), []string{`x\y.txt`}, []string{`d\e/`}, nil)
	if o.emptyDirsOnly {
		if err != nil || res.Deleted != 1 || len(res.Errors) != 1 || res.Errors[0].Key != `d\e/` {
			t.Fatalf("delete file and nonempty folder: %+v, %v", res, err)
		}
		wantContent(t, objs, `d\e/f`, []byte("in"))
		wantContent(t, objs, "x/y.txt", []byte("nested"))
		return
	}
	if err != nil || res.Deleted != 2 || len(res.Errors) != 0 {
		t.Errorf(`Delete(x\y.txt, d\e/) = %+v, %v, want 2 deleted`, res, err)
	}
	wantAll(t, objs, "x/y.txt")
	wantContent(t, objs, "x/y.txt", []byte("nested"))
}

func testDeleteKeys(t *testing.T, objs source.Objects) {
	upload(t, objs, "k1", []byte("1"))
	upload(t, objs, "k2", []byte("2"))
	res, err := objs.Delete(ctx(t), []string{"k1", "missing"}, nil, nil)
	if err != nil || res.Deleted != 2 || res.Errors == nil || len(res.Errors) != 0 {
		t.Errorf("Delete(k1, missing) = %+v, %v, want both deleted (a missing key is gone "+
			"already) and an empty, non-nil error list", res, err)
	}
	wantAll(t, objs, "k2")
}

func (o objectsOptions) testDeletePrefixes(t *testing.T, objs source.Objects) {
	for _, k := range []string{"d/1", "d/e/2", "keep"} {
		upload(t, objs, k, []byte(k))
	}
	var last [2]int
	res, err := objs.Delete(ctx(t), nil, []string{"d/"}, func(done, total int) { last = [2]int{done, total} })
	if o.emptyDirsOnly {
		if err != nil || res.Deleted != 0 || len(res.Errors) != 1 || res.Errors[0].Key != "d/" {
			t.Fatalf("delete nonempty folder: %+v, %v", res, err)
		}
		wantAll(t, objs, "d/1", "d/e/2", "keep")
		return
	}
	if err != nil || res.Deleted != 2 || len(res.Errors) != 0 {
		t.Fatalf("Delete(d/) = %+v, %v, want 2 deleted", res, err)
	}
	if last != [2]int{2, 2} {
		t.Errorf("Delete(d/) last progress = %v, want [2 2]", last)
	}
	wantListing(t, objs, "", []string{}, []string{"keep"})
	res, err = objs.Delete(ctx(t), nil, []string{"none/"}, nil)
	if err != nil || res.Deleted != 0 {
		t.Errorf("Delete(none/) = %+v, %v, want nothing deleted and no error", res, err)
	}
	wantAll(t, objs, "keep")
}

// testCanceledUpload cancels an upload once it has sent some of a large
// object: nothing of it may stay.
func (o objectsOptions) testCanceledUpload(t *testing.T, objs source.Objects) {
	c, cancel := context.WithCancel(ctx(t))
	defer cancel()
	p := pattern{size: 40 << 20, seed: 3}
	m := &meter{after: 1 << 20, stop: cancel}
	_, err := objs.Upload(c, "canceled.bin", p, p.size, m, source.WriteOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Upload(canceled.bin) canceled after 1 MiB = %v, want %v", err, context.Canceled)
	}
	wantAll(t, objs)
	if o.leftovers != nil {
		if left := o.leftovers(t, objs); len(left) != 0 {
			t.Errorf("leftovers of the canceled upload = %q, want none", left)
		}
	}
}

// testCanceledOverwrite cancels an upload over an object once it has sent
// some of it: the object keeps its content.
func (o objectsOptions) testCanceledOverwrite(t *testing.T, objs source.Objects) {
	upload(t, objs, "f.bin", []byte("original"))
	c, cancel := context.WithCancel(ctx(t))
	defer cancel()
	p := pattern{size: 8 << 20, seed: 4}
	m := &meter{after: 1 << 20, stop: cancel}
	_, err := objs.Upload(c, "f.bin", p, p.size, m, source.WriteOptions{})
	if o.noReplace {
		if err == nil || rpc.AsError(err).Kind() != rpc.KindAccessDenied {
			t.Fatalf("replace = %v", err)
		}
	} else if !errors.Is(err, context.Canceled) {
		t.Fatalf("Upload(f.bin) canceled after 1 MiB = %v, want %v", err, context.Canceled)
	}
	wantContent(t, objs, "f.bin", []byte("original"))
	wantAll(t, objs, "f.bin")
}

func testConcurrentUploads(t *testing.T, objs source.Objects) {
	var (
		wg   sync.WaitGroup
		want []string
	)
	errs := make([]error, 4)
	for i := range errs {
		k := fmt.Sprintf("c/%d/f.bin", i)
		want = append(want, k)
		wg.Go(func() {
			p := pattern{size: 64 << 10, seed: byte(i)}
			_, errs[i] = objs.Upload(ctx(t), k, p, p.size, nil, source.WriteOptions{})
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatalf("concurrent Upload() = %v", err)
	}
	wantAll(t, objs, want...)
	for i, k := range want {
		wantContent(t, objs, k, pattern{size: 64 << 10, seed: byte(i)}.bytes())
	}
}

func testExists(t *testing.T, objs source.Objects) {
	e, ok := objs.(source.Exister)
	if !ok {
		t.Skipf("%T is no source.Exister", objs)
	}
	upload(t, objs, "there.txt", []byte("x"))
	for key, want := range map[string]bool{"there.txt": true, "missing.txt": false} {
		if got, err := e.Exists(ctx(t), key); err != nil || got != want {
			t.Errorf("Exists(%q) = %v, %v, want %v", key, got, err, want)
		}
	}
}

func testObjectCopy(t *testing.T, objs source.Objects) {
	c, ok := objs.(source.ObjectCopier)
	if !ok {
		t.Skipf("%T is no source.ObjectCopier", objs)
	}
	upload(t, objs, "src/a.txt", []byte("copy me"))
	copied, err := c.Copy(ctx(t), source.ObjectRef{Key: "src/a.txt"}, "dst/deep/a.txt", source.CopyOptions{})
	if err != nil {
		t.Fatalf("Copy(src/a.txt, dst/deep/a.txt) = %v", err)
	}
	if copied.Source.Size != 7 {
		t.Errorf("Copy() source = %+v, want size 7", copied.Source)
	}
	wantContent(t, objs, "dst/deep/a.txt", []byte("copy me"))
	wantContent(t, objs, "src/a.txt", []byte("copy me"))
}

// testDeleteCopied: an object is removed by what its copy recorded only
// while it is that object. A storage that cannot condition the removal
// refuses it and keeps the object.
func testDeleteCopied(t *testing.T, objs source.Objects) {
	d, ok := objs.(source.CopiedSourceRemover)
	if !ok {
		t.Skipf("%T is no source.CopiedSourceRemover", objs)
	}
	upload(t, objs, "dc/a.txt", []byte("copied"))
	info, err := objs.Head(ctx(t), source.ObjectRef{Key: "dc/a.txt"}, source.ReadOptions{})
	if err != nil {
		t.Fatalf("Head(dc/a.txt) = %v", err)
	}
	// Replaced by deleting and writing anew: not every storage writes over
	// a file.
	if _, err := objs.Delete(ctx(t), []string{"dc/a.txt"}, nil, nil); err != nil {
		t.Fatalf("Delete(dc/a.txt) = %v", err)
	}
	upload(t, objs, "dc/a.txt", []byte("written since"))
	if err := d.DeleteCopied(ctx(t), info); err == nil {
		t.Errorf("DeleteCopied(a replaced object) = nil, want an error")
	}
	wantContent(t, objs, "dc/a.txt", []byte("written since"))
	wantListing(t, objs, "dc/", []string{}, []string{"dc/a.txt"})

	if info, err = objs.Head(ctx(t), source.ObjectRef{Key: "dc/a.txt"}, source.ReadOptions{}); err != nil {
		t.Fatalf("Head(dc/a.txt) = %v", err)
	}
	if err := d.DeleteCopied(ctx(t), info); err != nil {
		wantContent(t, objs, "dc/a.txt", []byte("written since"))
		t.Skipf("DeleteCopied() = %v: the storage cannot condition the removal", err)
	}
	wantListing(t, objs, "dc/", []string{}, []string{})
}

func (o objectsOptions) testMove(t *testing.T, objs source.Objects) {
	mv, ok := objs.(source.Mover)
	if !ok {
		t.Skipf("%T is no source.Mover", objs)
	}
	upload(t, objs, "m/a.txt", []byte("move me"))
	upload(t, objs, "n/b.txt", []byte("replaced"))
	size, err := mv.Move(ctx(t), "m/a.txt", "n/b.txt", false)
	if o.noReplace || o.emptyDirsOnly {
		if err == nil {
			t.Fatalf("unsafe move replaced the target")
		}
		wantContent(t, objs, "m/a.txt", []byte("move me"))
		wantContent(t, objs, "n/b.txt", []byte("replaced"))
		return
	}
	if err != nil || size != 7 {
		t.Fatalf("Move(m/a.txt, n/b.txt) = %d, %v, want 7", size, err)
	}
	wantContent(t, objs, "n/b.txt", []byte("move me"))
	if err := mv.RemoveEmptyFolders(ctx(t), []string{"m/"}); err != nil {
		t.Fatalf("RemoveEmptyFolders(m/) = %v", err)
	}
	wantListing(t, objs, "", []string{"n/"}, []string{})
}
