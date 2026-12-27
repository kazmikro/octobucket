package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
)

// The wire tests pin the exact JSON the browser methods answer with: field
// names, omitempty, [] against null. Refactorings of the types behind them
// must keep these results byte for byte.

// wireBackend is an App served over in-memory JSON-RPC.
type wireBackend struct {
	t      *testing.T
	in     *io.PipeWriter
	nextID atomic.Int64

	mu      sync.Mutex
	pending map[string]chan rpc.Message
	notes   []rpc.Message

	// close stops the backend before the end of the test (idempotent).
	close func()
}

// pathsProvider is the testdir provider with the browser, transfers and
// copies on: a kind addressed by paths, as FTP is, without a server.
type pathsProvider struct {
	source.Provider
}

func (p pathsProvider) Matrix() []source.Feature {
	m := p.Provider.Matrix()
	for i, f := range m {
		switch f.ID {
		case source.FeatureBrowse, source.FeatureTransfers, source.FeatureServerCopy:
			m[i] = source.Feature{ID: f.ID, Status: source.StatusSupported}
		}
	}
	return m
}

func wireRegistry(t *testing.T) *source.Registry {
	t.Helper()
	reg, err := source.NewRegistry([]source.Kind{s3kind.Kind{}, ftpkind.Kind{}, testdir.Kind{}},
		minio.New(), pathsProvider{Provider: testdir.New()})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	// The factories of provider/builtin, which app.New starts.
	factories := map[source.KindID]source.RuntimeFactory{
		s3kind.KindID: func(env source.Env) (source.Runtime, error) {
			return s3x.NewRuntime(s3x.NewClients(env.Conns, env.Registry)), nil
		},
		testdir.KindID: func(env source.Env) (source.Runtime, error) {
			return testdir.NewRuntime(env.Registry), nil
		},
	}
	for k, f := range factories {
		if err := reg.SetRuntimeFactory(k, f); err != nil {
			t.Fatalf("SetRuntimeFactory(%s): %v", k, err)
		}
	}
	return reg
}

func startWireBackend(t *testing.T) *wireBackend {
	t.Helper()
	return startWireBackendIn(t, t.TempDir())
}

func startWireBackendIn(t *testing.T, dir string) *wireBackend {
	t.Helper()
	reqR, reqW := io.Pipe()
	resR, resW := io.Pipe()
	srv := rpc.NewServer(resW)
	a, err := New(srv, Config{
		ConfigDir: dir, Providers: wireRegistry(t), Keyring: "memory", Debug: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	b := &wireBackend{t: t, in: reqW, pending: make(map[string]chan rpc.Message)}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = srv.Serve(context.Background(), reqR)
	}()
	read := make(chan struct{})
	go func() {
		defer close(read)
		sc := bufio.NewScanner(resR)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var m rpc.Message
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				continue
			}
			b.mu.Lock()
			if m.ID == nil {
				b.notes = append(b.notes, m)
				b.mu.Unlock()
				continue
			}
			ch := b.pending[string(m.ID)]
			delete(b.pending, string(m.ID))
			b.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}()
	var once sync.Once
	b.close = func() {
		once.Do(func() {
			_ = reqW.Close()
			<-served
			a.Close()
			_ = resW.Close()
			<-read
		})
	}
	t.Cleanup(b.close)
	return b
}

// call returns the raw result of a request; an RPC error fails the test.
func (b *wireBackend) call(method string, params any) string {
	b.t.Helper()
	res, rerr := b.try(method, params)
	if rerr != nil {
		b.t.Fatalf("%s(%v): %v", method, params, rerr)
	}
	return res
}

func (b *wireBackend) try(method string, params any) (string, *rpc.Error) {
	b.t.Helper()
	n := b.nextID.Add(1)
	ch := make(chan rpc.Message, 1)
	b.mu.Lock()
	b.pending[fmt.Sprint(n)] = ch
	b.mu.Unlock()
	line, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": n, "method": method, "params": params})
	if err != nil {
		b.t.Fatalf("encode %s: %v", method, err)
	}
	if _, err := b.in.Write(append(line, '\n')); err != nil {
		b.t.Fatalf("write %s: %v", method, err)
	}
	select {
	case m := <-ch:
		return string(m.Result), m.Error
	case <-time.After(10 * time.Second):
		b.t.Fatalf("%s: no answer", method)
		return "", nil
	}
}

// notified returns the params of the notifications of method so far, in
// order. A notification is written before the reply of the call that sent it.
func (b *wireBackend) notified(method string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, m := range b.notes {
		if m.Method == method {
			out = append(out, string(m.Params))
		}
	}
	return out
}

func (b *wireBackend) createConnection(draft map[string]any) string {
	b.t.Helper()
	var c struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(b.call("connection.create", draft)), &c); err != nil {
		b.t.Fatalf("connection.create result: %v", err)
	}
	return c.ID
}

func wantJSON(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s =\n%s\nwant\n%s", what, got, want)
	}
}

const wireTime = "2026-01-02T03:04:05.000Z"

// fakeS3 answers the requests of the browser methods on bucket "b" with
// fixed content: folder "dir/" with a marker, a file and a sub-folder,
// an empty folder "empty/", object "a.txt" with every head field and
// "plain.txt" with none of the optional ones.
type fakeS3 struct{}

func (fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	w.Header().Set("Content-Type", "application/xml")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/":
		fmt.Fprint(w, `<ListAllMyBucketsResult><Owner><ID>o</ID></Owner><Buckets>`+
			`<Bucket><Name>b</Name><CreationDate>`+wireTime+`</CreationDate></Bucket>`+
			`<Bucket><Name>c</Name><CreationDate>`+wireTime+`</CreationDate></Bucket>`+
			`</Buckets></ListAllMyBucketsResult>`)
	case r.Method == http.MethodGet && q.Has("versions"):
		fmt.Fprint(w, `<ListVersionsResult><Name>b</Name><IsTruncated>false</IsTruncated>`+
			`<Version><Key>a.txt</Key><VersionId>v2</VersionId><IsLatest>true</IsLatest>`+
			`<LastModified>`+wireTime+`</LastModified><ETag>"e2"</ETag><Size>2</Size>`+
			`<StorageClass>STANDARD</StorageClass></Version>`+
			`<DeleteMarker><Key>ghost.txt</Key><VersionId>d2</VersionId><IsLatest>true</IsLatest>`+
			`<LastModified>`+wireTime+`</LastModified></DeleteMarker>`+
			`<DeleteMarker><Key>gone.txt</Key><VersionId>d1</VersionId><IsLatest>true</IsLatest>`+
			`<LastModified>`+wireTime+`</LastModified></DeleteMarker>`+
			`<Version><Key>gone.txt</Key><VersionId>v1</VersionId><IsLatest>false</IsLatest>`+
			`<LastModified>2026-01-01T03:04:05.000Z</LastModified><ETag>"e1"</ETag><Size>1</Size>`+
			`<StorageClass>STANDARD</StorageClass></Version>`+
			`</ListVersionsResult>`)
	case r.Method == http.MethodGet && q.Get("list-type") == "2":
		fmt.Fprint(w, listBucketResult(q.Get("prefix"), q.Get("delimiter")))
	case r.Method == http.MethodHead && r.URL.Path == "/b/a.txt":
		h := w.Header()
		h.Set("Content-Length", "3")
		h.Set("ETag", `"e3"`)
		h.Set("Content-Type", "text/plain")
		h.Set("Last-Modified", "Fri, 02 Jan 2026 03:04:05 GMT")
		h.Set("X-Amz-Meta-Owner", "qa")
		h.Set("X-Amz-Version-Id", "v3")
		h.Set("X-Amz-Storage-Class", "GLACIER")
		h.Set("X-Amz-Server-Side-Encryption", "aws:kms")
		h.Set("X-Amz-Server-Side-Encryption-Aws-Kms-Key-Id", "kms-1")
		h.Set("X-Amz-Object-Lock-Mode", "GOVERNANCE")
		h.Set("X-Amz-Object-Lock-Retain-Until-Date", "2027-01-02T03:04:05Z")
		h.Set("X-Amz-Object-Lock-Legal-Hold", "ON")
	case r.Method == http.MethodHead && r.URL.Path == "/b/plain.txt":
		h := w.Header()
		h.Del("Content-Type")
		h.Set("Content-Length", "0")
		h.Set("Last-Modified", "Fri, 02 Jan 2026 03:04:05 GMT")
	case r.Method == http.MethodHead:
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodPost && q.Has("delete"):
		body, _ := io.ReadAll(r.Body)
		out := `<DeleteResult>`
		if strings.Contains(string(body), "<Key>locked.txt</Key>") {
			out += `<Error><Key>locked.txt</Key><Code>AccessDenied</Code>` +
				`<Message>Access Denied</Message></Error>`
		}
		fmt.Fprint(w, out+`</DeleteResult>`)
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func listBucketResult(prefix, delimiter string) string {
	out := `<ListBucketResult><Name>b</Name><Prefix>` + prefix + `</Prefix>`
	content := func(key string, size int) string {
		return fmt.Sprintf(`<Contents><Key>%s</Key><LastModified>%s</LastModified>`+
			`<ETag>"e%d"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`,
			key, wireTime, size, size)
	}
	switch {
	case prefix == "dir/" && delimiter == "/":
		out += `<IsTruncated>true</IsTruncated><NextContinuationToken>next-1</NextContinuationToken>` +
			content("dir/", 0) + content("dir/a.txt", 3) +
			`<CommonPrefixes><Prefix>dir/sub/</Prefix></CommonPrefixes>`
	case prefix == "dir/":
		out += `<IsTruncated>false</IsTruncated>` +
			content("dir/", 0) + content("dir/a.txt", 3) + content("dir/sub/b.txt", 5)
	case prefix == "dir/s" && delimiter == "":
		out += `<IsTruncated>false</IsTruncated>` + content("dir/sub/b.txt", 5)
	default:
		out += `<IsTruncated>false</IsTruncated>`
	}
	return out + `</ListBucketResult>`
}

func TestWire_S3Form(t *testing.T) {
	srv := httptest.NewServer(fakeS3{})
	t.Cleanup(srv.Close)
	b := startWireBackend(t)
	conn := b.createConnection(map[string]any{
		"name": "s3", "provider": "minio",
		"settings": map[string]any{"endpoint": srv.URL, "accessKeyId": "AK"},
		"secrets":  map[string]any{"secretAccessKey": "secret"},
	})
	in := func(extra map[string]any) map[string]any {
		p := map[string]any{"connectionId": conn, "bucket": "b"}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}
	tests := []struct {
		name   string
		method string
		params map[string]any
		want   string
	}{
		{
			name: "bucket.list", method: "bucket.list", params: map[string]any{"connectionId": conn},
			want: `{"items":[{"name":"b","created":"2026-01-02T03:04:05Z"},` +
				`{"name":"c","created":"2026-01-02T03:04:05Z"}]}`,
		},
		{
			name: "object.list", method: "object.list", params: in(map[string]any{"prefix": "dir/"}),
			want: `{"prefixes":["dir/sub/"],"objects":[{"key":"dir/a.txt","size":3,` +
				`"lastModified":"2026-01-02T03:04:05Z","etag":"e3","storageClass":"STANDARD"}],` +
				`"nextToken":"next-1","order":"name","complete":false}`,
		},
		{
			name: "object.list empty", method: "object.list", params: in(map[string]any{"prefix": "empty/"}),
			want: `{"prefixes":[],"objects":[],"nextToken":"","order":"name","complete":true}`,
		},
		{
			name: "object.list recursive", method: "object.list",
			params: in(map[string]any{"prefix": "dir/", "recursive": true}),
			want: `{"prefixes":[],"objects":[` +
				`{"key":"dir/","size":0,"lastModified":"2026-01-02T03:04:05Z","etag":"e0","storageClass":"STANDARD"},` +
				`{"key":"dir/a.txt","size":3,"lastModified":"2026-01-02T03:04:05Z","etag":"e3","storageClass":"STANDARD"},` +
				`{"key":"dir/sub/b.txt","size":5,"lastModified":"2026-01-02T03:04:05Z","etag":"e5","storageClass":"STANDARD"}` +
				`],"nextToken":"","order":"name","complete":true}`,
		},
		{
			name: "object.list search", method: "object.list",
			params: in(map[string]any{"prefix": "dir/", "search": "s"}),
			want: `{"prefixes":[],"objects":[` +
				`{"key":"dir/sub/b.txt","size":5,"lastModified":"2026-01-02T03:04:05Z","etag":"e5","storageClass":"STANDARD"}` +
				`],"nextToken":"","order":"name","complete":true}`,
		},
		{
			name: "object.head", method: "object.head", params: in(map[string]any{"key": "a.txt"}),
			want: `{"key":"a.txt","size":3,"lastModified":"2026-01-02T03:04:05Z","etag":"e3",` +
				`"storageClass":"GLACIER","contentType":"text/plain","versionId":"v3",` +
				`"metadata":{"owner":"qa"},"lockMode":"GOVERNANCE",` +
				`"retainUntil":"2027-01-02T03:04:05Z","legalHold":true,` +
				`"encryption":{"mode":"sseKms","kmsKeyId":"kms-1"}}`,
		},
		{
			name: "object.head plain", method: "object.head", params: in(map[string]any{"key": "plain.txt"}),
			want: `{"key":"plain.txt","size":0,"lastModified":"2026-01-02T03:04:05Z","etag":"",` +
				`"storageClass":"STANDARD","contentType":"","metadata":{},` +
				`"encryption":{"mode":"notDetected"}}`,
		},
		{
			name: "object.count", method: "object.count", params: in(map[string]any{"prefix": "dir/"}),
			want: `{"objects":3,"bytes":8}`,
		},
		{
			name: "object.count empty", method: "object.count", params: in(map[string]any{"prefix": "empty/"}),
			want: `{"objects":0,"bytes":0}`,
		},
		{
			name: "object.delete", method: "object.delete", params: in(map[string]any{"keys": []string{"a.txt"}}),
			want: `{"deleted":1,"failed":0,"errors":[]}`,
		},
		{
			name: "object.delete with a failure", method: "object.delete",
			params: in(map[string]any{"keys": []string{"a.txt", "locked.txt"}}),
			want:   `{"deleted":1,"failed":1,"errors":[{"key":"locked.txt","code":"AccessDenied","message":"Access Denied"}]}`,
		},
		{
			name: "object.listVersions", method: "object.listVersions",
			params: in(map[string]any{"prefix": "", "recursive": true}),
			want: `{"prefixes":[],"versions":[` +
				`{"key":"a.txt","versionId":"v2","isLatest":true,"isDeleteMarker":false,"size":2,` +
				`"lastModified":"2026-01-02T03:04:05Z","etag":"e2","storageClass":"STANDARD"},` +
				`{"key":"ghost.txt","versionId":"d2","isLatest":true,"isDeleteMarker":true,"size":0,` +
				`"lastModified":"2026-01-02T03:04:05Z"},` +
				`{"key":"gone.txt","versionId":"d1","isLatest":true,"isDeleteMarker":true,"size":0,` +
				`"lastModified":"2026-01-02T03:04:05Z"},` +
				`{"key":"gone.txt","versionId":"v1","isLatest":false,"isDeleteMarker":false,"size":1,` +
				`"lastModified":"2026-01-01T03:04:05Z","etag":"e1","storageClass":"STANDARD"}` +
				`],"nextToken":""}`,
		},
		{
			name: "object.listDeleted", method: "object.listDeleted", params: in(map[string]any{"prefix": ""}),
			want: `{"items":[` +
				`{"key":"ghost.txt","deletedAt":"2026-01-02T03:04:05Z","markers":1,"versionCount":0,"lastSize":0,"restoreBlocked":"noVersions"},` +
				`{"key":"gone.txt","deletedAt":"2026-01-02T03:04:05Z","markers":1,"versionCount":1,` +
				`"lastVersionId":"v1","lastSize":1,"lastModified":"2026-01-01T03:04:05Z",` +
				`"lastStorageClass":"STANDARD"}` +
				`],"nextToken":"","scanned":4}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantJSON(t, tt.name, b.call(tt.method, tt.params), tt.want)
		})
	}
}

var (
	wireTimeRe = regexp.MustCompile(`"\d{4}-\d\d-\d\dT[^"]*"`)
	wireIDRe   = regexp.MustCompile(`"id":"[^"]*"`)
)

// stable replaces what differs from run to run: times (local file times are
// in the local zone) and transfer ids; the field order stays.
func stable(s, root string) string {
	s = strings.ReplaceAll(s, root, "ROOT")
	s = wireTimeRe.ReplaceAllString(s, `"TIME"`)
	return wireIDRe.ReplaceAllString(s, `"id":"ID"`)
}

func writeWireFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func TestWire_FilesForm(t *testing.T) {
	root := t.TempDir()
	writeWireFile(t, filepath.Join(root, "dir", "a.txt"), "abc")
	writeWireFile(t, filepath.Join(root, "dir", "sub", "b.txt"), "hello")
	writeWireFile(t, filepath.Join(root, "full", "c.txt"), "c")
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	b := startWireBackend(t)
	conn := b.createConnection(map[string]any{
		"name": "dir", "provider": "testdir", "settings": map[string]any{"root": root},
	})
	in := func(extra map[string]any) map[string]any {
		p := map[string]any{"connectionId": conn}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}
	tests := []struct {
		name   string
		method string
		params map[string]any
		want   string
	}{
		{
			name: "object.list", method: "object.list", params: in(map[string]any{"prefix": "dir/"}),
			want: `{"prefixes":["dir/sub/"],"objects":[{"key":"dir/a.txt","size":3,` +
				`"lastModified":"TIME","etag":"","storageClass":""}],"nextToken":"","order":"name","complete":true}`,
		},
		{
			name: "object.list empty", method: "object.list", params: in(map[string]any{"prefix": "empty/"}),
			want: `{"prefixes":[],"objects":[],"nextToken":"","order":"name","complete":true}`,
		},
		{
			name: "object.list recursive", method: "object.list",
			params: in(map[string]any{"prefix": "dir/", "recursive": true}),
			want: `{"prefixes":[],"objects":[` +
				`{"key":"dir/a.txt","size":3,"lastModified":"TIME","etag":"","storageClass":""},` +
				`{"key":"dir/sub/b.txt","size":5,"lastModified":"TIME","etag":"","storageClass":""}` +
				`],"nextToken":"","order":"name","complete":true}`,
		},
		{
			name: "object.list search", method: "object.list",
			params: in(map[string]any{"prefix": "dir/", "search": "sub"}),
			want: `{"prefixes":[],"objects":[` +
				`{"key":"dir/sub/b.txt","size":5,"lastModified":"TIME","etag":"","storageClass":""}` +
				`],"nextToken":"","order":"name","complete":true}`,
		},
		{
			name: "object.list list", method: "object.list",
			params: in(map[string]any{"prefix": "full/", "list": "nope\ngone/\ndir/sub/\ndir/a.txt\ndir/a"}),
			want: `{"prefixes":[],"objects":[` +
				`{"key":"dir/a.txt","size":3,"lastModified":"TIME","etag":"","storageClass":""},` +
				`{"key":"dir/sub/b.txt","size":5,"lastModified":"TIME","etag":"","storageClass":""}` +
				`],"nextToken":"","order":"name","complete":true,"missing":["dir/a","gone/*","nope"]}`,
		},
		{
			name: "object.checkList", method: "object.checkList", params: map[string]any{"list": "*"},
			want: `{"field":"list","reason":"keyListBarePrefix"}`,
		},
		{
			name: "object.head", method: "object.head", params: in(map[string]any{"key": "dir/a.txt"}),
			want: `{"key":"dir/a.txt","size":3,"lastModified":"TIME","etag":"","storageClass":"",` +
				`"contentType":"","metadata":{},"encryption":{"mode":""}}`,
		},
		{
			name: "object.count", method: "object.count", params: in(map[string]any{"prefix": "dir/"}),
			want: `{"objects":2,"bytes":8}`,
		},
		{
			name: "object.count empty", method: "object.count", params: in(map[string]any{"prefix": "empty/"}),
			want: `{"objects":0,"bytes":0}`,
		},
		{
			name: "object.delete", method: "object.delete",
			params: in(map[string]any{"keys": []string{"dir/a.txt", "missing.txt"}}),
			want:   `{"deleted":2,"failed":0,"errors":[]}`,
		},
		{
			name: "object.delete with a failure", method: "object.delete",
			params: in(map[string]any{"keys": []string{"full"}}),
			want:   `{"deleted":0,"failed":1,"errors":[{"key":"full","code":"conflict","message":"folder is not empty: remove ROOT/full: directory not empty"}]}`,
		},
		{
			name: "transfer.list empty", method: "transfer.list", params: map[string]any{},
			want: `{"items":[]}`,
		},
		{
			name: "copy.list empty", method: "copy.list", params: map[string]any{},
			want: `{"items":[]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantJSON(t, tt.name, stable(b.call(tt.method, tt.params), root), tt.want)
		})
	}
}

// waitFor calls method until its result, made stable, has no running item.
func (b *wireBackend) waitFor(method, root string) string {
	b.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		res := stable(b.call(method, map[string]any{}), root)
		if !strings.Contains(res, `"state":"running"`) && !strings.Contains(res, `"state":"queued"`) {
			return res
		}
		if time.Now().After(deadline) {
			b.t.Fatalf("%s: still running: %s", method, res)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var wireStateRe = regexp.MustCompile(
	`"state":"(queued|running|done)","bytes":\d+(.*)"active":(true|false),"ended":(true|false)`)

func TestWire_FilesTransfersAndCopies(t *testing.T) {
	root := t.TempDir()
	local := t.TempDir()
	writeWireFile(t, filepath.Join(root, "dir", "sub", "b.txt"), "hello")
	writeWireFile(t, filepath.Join(local, "up.txt"), "upload")
	b := startWireBackend(t)
	conn := b.createConnection(map[string]any{
		"name": "dir", "provider": "testdir", "settings": map[string]any{"root": root},
	})
	stableLocal := func(s string) string { return strings.ReplaceAll(stable(s, root), local, "LOCAL") }

	up := b.call("transfer.upload", map[string]any{
		"connectionId": conn, "prefix": "up/", "localPath": filepath.Join(local, "up.txt"),
	})
	wantJSON(t, "transfer.upload",
		wireStateRe.ReplaceAllString(stableLocal(up), `"state":"S","bytes":0${2}"active":A,"ended":E`),
		`{"items":[{"id":"ID","kind":"upload","connectionId":"`+conn+`","bucket":"","key":"up/up.txt",`+
			`"localPath":"LOCAL/up.txt","state":"S","bytes":0,"total":6,"started":"TIME","active":A,"ended":E}],`+
			`"conflicts":[],"skipped":[],"skippedCounts":{}}`)
	wantJSON(t, "transfer.list after the upload", strings.ReplaceAll(b.waitFor("transfer.list", root), local, "LOCAL"),
		`{"items":[{"id":"ID","kind":"upload","connectionId":"`+conn+`","bucket":"","key":"up/up.txt",`+
			`"localPath":"LOCAL/up.txt","state":"done","bytes":6,"total":6,`+
			`"started":"TIME","finished":"TIME","active":false,"ended":true}]}`)
	again, rerr := b.try("transfer.upload", map[string]any{
		"connectionId": conn, "prefix": "up/", "localPath": filepath.Join(local, "up.txt"),
	})
	if rerr != nil {
		t.Fatalf("transfer.upload again: %v", rerr)
	}
	wantJSON(t, "transfer.upload onto an existing file", again,
		`{"items":[],"conflicts":["up/up.txt"],"skipped":[],"skippedCounts":{}}`)

	// A batch answers once for all its paths: the existing keys of all, the
	// paths not uploaded for them, the paths refused.
	writeWireFile(t, filepath.Join(local, "new.txt"), "new")
	batch, rerr := b.try("transfer.upload", map[string]any{
		"connectionId": conn, "prefix": "up/", "localPaths": []string{
			filepath.Join(local, "up.txt"), filepath.Join(local, "new.txt"), filepath.Join(local, "gone.txt"),
		},
	})
	if rerr != nil {
		t.Fatalf("transfer.upload batch: %v", rerr)
	}
	wantJSON(t, "transfer.upload batch",
		wireStateRe.ReplaceAllString(stableLocal(batch), `"state":"S","bytes":0${2}"active":A,"ended":E`),
		`{"items":[{"id":"ID","kind":"upload","connectionId":"`+conn+`","bucket":"","key":"up/new.txt",`+
			`"localPath":"LOCAL/new.txt","state":"S","bytes":0,"total":3,"started":"TIME","active":A,"ended":E}],`+
			`"conflicts":["up/up.txt"],"conflictPaths":["LOCAL/up.txt"],`+
			`"errors":[{"localPath":"LOCAL/gone.txt","error":{"code":-32000,`+
			`"message":"stat LOCAL/gone.txt: no such file or directory",`+
			`"data":{"kind":"notFound"}}}],"skipped":[],"skippedCounts":{}}`)
	one := filepath.Join(local, "one", "same.txt")
	two := filepath.Join(local, "two", "same.txt")
	writeWireFile(t, one, "first")
	writeWireFile(t, two, "second")
	duplicates := b.call("transfer.upload", map[string]any{
		"connectionId": conn, "prefix": "up/", "localPaths": []string{one, two},
	})
	collision := func(path string) string {
		return `{"localPath":"` + path + `","error":{"code":-32000,` +
			`"message":"these paths of the upload would be stored under \"up/same.txt\": LOCAL/one/same.txt, LOCAL/two/same.txt",` +
			`"data":{"kind":"validation","detail":"uploadBatchCollision","field":"localPaths",` +
			`"params":{"key":"up/same.txt","paths":["LOCAL/one/same.txt","LOCAL/two/same.txt"]}}}}`
	}
	wantJSON(t, "batch with two inputs for the same key", stableLocal(duplicates),
		`{"items":[],"conflicts":[],"conflictPaths":[],"errors":[`+
			collision("LOCAL/one/same.txt")+`,`+collision("LOCAL/two/same.txt")+`],`+
			`"skipped":[],"skippedCounts":{}}`)
	if _, err := os.Stat(filepath.Join(root, "up", "same.txt")); !os.IsNotExist(err) {
		t.Fatalf("duplicate destination exists after ask: %v", err)
	}

	// What a folder leaves out is reported; a folder with no file is refused.
	writeWireFile(t, filepath.Join(local, "tree", "f.txt"), "f")
	for _, dir := range []string{filepath.Join(local, "tree", "empty"), filepath.Join(local, "bare")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("os.MkdirAll: %v", err)
		}
	}
	trees := b.call("transfer.upload", map[string]any{
		"connectionId": conn, "prefix": "up/", "localPaths": []string{
			filepath.Join(local, "tree"), filepath.Join(local, "bare"),
		},
	})
	wantJSON(t, "transfer.upload of folders with nothing in them",
		wireStateRe.ReplaceAllString(stableLocal(trees), `"state":"S","bytes":0${2}"active":A,"ended":E`),
		`{"items":[{"id":"ID","kind":"upload","connectionId":"`+conn+`","bucket":"","key":"up/tree/f.txt",`+
			`"localPath":"LOCAL/tree/f.txt","state":"S","bytes":0,"total":1,"started":"TIME","active":A,"ended":E}],`+
			`"conflicts":[],"conflictPaths":[],`+
			`"errors":[{"localPath":"LOCAL/bare","error":{"code":-32000,`+
			`"message":"LOCAL/bare has no file to upload (skipped: 1 emptyFolder)",`+
			`"data":{"kind":"validation","detail":"nothingToUpload","field":"localPath",`+
			`"params":{"emptyFolder":1}}}}],`+
			`"skipped":[{"localPath":"LOCAL/bare","reason":"emptyFolder"},`+
			`{"localPath":"LOCAL/tree/empty","reason":"emptyFolder"}],"skippedCounts":{"emptyFolder":2}}`)
	b.waitFor("transfer.list", root)
	cleared := b.call("transfer.clearFinished", nil)
	wantJSON(t, "transfer.clearFinished", cleared, `{"items":[]}`)

	start := b.call("copy.start", map[string]any{
		"connectionId": conn, "prefix": "dir/", "prefixes": []string{"dir/sub/"},
		"destPrefix": "copied/", "mode": "copy",
	})
	wantJSON(t, "copy.start", stable(start, root),
		`{"copy":{"id":"ID","connectionId":"`+conn+`","bucket":"","prefix":"dir/","destBucket":"",`+
			`"destPrefix":"copied/","mode":"copy","state":"running","total":1,"copied":0,"bytes":0,`+
			`"skipped":0,"deleted":0,"kept":0,"failed":0,"errors":[],"started":"TIME"},"conflicts":[]}`)
	wantJSON(t, "copy.list after the copy", b.waitFor("copy.list", root),
		`{"items":[{"id":"ID","connectionId":"`+conn+`","bucket":"","prefix":"dir/","destBucket":"",`+
			`"destPrefix":"copied/","mode":"copy","state":"done","total":1,"copied":1,"bytes":5,`+
			`"skipped":0,"deleted":0,"kept":0,"failed":0,"errors":[],"started":"TIME","finished":"TIME"}]}`)
	conflicts := b.call("copy.start", map[string]any{
		"connectionId": conn, "prefix": "dir/", "keys": []string{"dir/sub/b.txt"},
		"destPrefix": "copied/", "mode": "copy",
	})
	wantJSON(t, "copy.start onto an existing file", conflicts, `{"conflicts":["copied/sub/b.txt"]}`)
}

// What the fake server cannot produce (the encryption a listing shows comes
// from the catalog of checks) is pinned by marshalling.
func TestWire_RememberedEncryption(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	enc := &s3x.Encryption{Mode: s3x.EncryptionCustomerKey, KeyID: "k1"}
	tests := []struct {
		name string
		give any
		want string
	}{
		{
			name: "object", give: s3x.Object{Key: "a", Size: 1, LastModified: at, ETag: "e",
				StorageClass: "STANDARD", Encryption: enc},
			want: `{"key":"a","size":1,"lastModified":"2026-01-02T03:04:05Z","etag":"e",` +
				`"storageClass":"STANDARD","encryption":{"mode":"sseC","keyId":"k1"}}`,
		},
		{
			name: "version", give: s3x.Version{Key: "a", VersionID: "v", IsLatest: true, Size: 1,
				LastModified: at, ETag: "e", StorageClass: "STANDARD", Encryption: enc},
			want: `{"key":"a","versionId":"v","isLatest":true,"isDeleteMarker":false,"size":1,` +
				`"lastModified":"2026-01-02T03:04:05Z","etag":"e","storageClass":"STANDARD",` +
				`"encryption":{"mode":"sseC","keyId":"k1"}}`,
		},
		{
			name: "list page without slices", give: s3x.ListPage{},
			want: `{"prefixes":null,"objects":null,"nextToken":""}`,
		},
		{
			name: "delete result without failures", give: s3x.DeleteResult{Deleted: 1},
			want: `{"deleted":1,"failed":0,"errors":null}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.give)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			wantJSON(t, tt.name, string(got), tt.want)
		})
	}
}
