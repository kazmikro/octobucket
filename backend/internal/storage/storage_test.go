package storage

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// fakeKind is a kind with nothing of its own: the tests give each runtime
// combination a kind.
type fakeKind struct{ id source.KindID }

func (k fakeKind) ID() source.KindID                                               { return k.id }
func (fakeKind) SecretNames() []string                                             { return nil }
func (fakeKind) Describe(source.Provider) source.Form                              { return source.Form{} }
func (fakeKind) Normalize(source.Provider, *source.Draft, source.SecretMode) error { return nil }
func (fakeKind) Summary(source.Provider, json.RawMessage) string                   { return "" }
func (fakeKind) StorageKey(source.Provider, json.RawMessage) string                { return "" }
func (fakeKind) StorageRoot(source.Provider, json.RawMessage) string               { return "" }
func (fakeKind) NormalizePrefix(p string) (string, error)                          { return p, nil }

// fakeProvider documents buckets and browse as given, nothing else.
type fakeProvider struct {
	id              string
	kind            source.KindID
	buckets, browse source.Status
}

func (p fakeProvider) ID() string          { return p.id }
func (p fakeProvider) Kind() source.KindID { return p.kind }
func (fakeProvider) Info() source.Info     { return source.Info{} }

func (p fakeProvider) Matrix() []source.Feature {
	m := make([]source.Feature, 0, len(source.Features()))
	for _, id := range source.Features() {
		f := source.Feature{ID: id, Status: source.StatusUnsupported, Reason: source.ReasonNotApplicable}
		switch id {
		case source.FeatureBuckets:
			f = source.Feature{ID: id, Status: p.buckets}
		case source.FeatureBrowse:
			f = source.Feature{ID: id, Status: p.browse}
		}
		m = append(m, f)
	}
	return m
}

// counts is what the fakes were asked.
type counts struct {
	targets, opens, closes int
	buckets                int
	bucketObjects          []string
}

type plainRuntime struct{}

func (plainRuntime) Test(context.Context, source.Target) (source.TestResult, error) {
	return source.TestResult{}, nil
}

func (plainRuntime) Remote(context.Context, source.Target, source.Location) (source.Remote, error) {
	return source.Remote{}, nil
}

type filesRuntime struct {
	plainRuntime

	c       *counts
	openErr error
}

func (r filesRuntime) Files(context.Context, source.Target) (source.Files, error) {
	if r.openErr != nil {
		return nil, r.openErr
	}
	r.c.opens++
	return &fakeFiles{c: r.c}, nil
}

type bucketsRuntime struct {
	plainRuntime

	c   *counts
	err error
}

func (r bucketsRuntime) Buckets(context.Context, string) (source.Buckets, error) {
	if r.err != nil {
		return nil, r.err
	}
	r.c.buckets++
	return fakeBuckets{c: r.c}, nil
}

func (r bucketsRuntime) TargetBuckets(ctx context.Context, t source.Target) (source.Buckets, error) {
	return r.Buckets(ctx, t.ConnID)
}

type bothRuntime struct {
	filesRuntime

	b bucketsRuntime
}

func (r bothRuntime) Buckets(ctx context.Context, connID string) (source.Buckets, error) {
	return r.b.Buckets(ctx, connID)
}

func (r bothRuntime) TargetBuckets(ctx context.Context, t source.Target) (source.Buckets, error) {
	return r.b.TargetBuckets(ctx, t)
}

type fakeBuckets struct {
	source.Buckets

	c *counts
}

// Objects opens bucket "versioned" with versions; "plain" counts its Close.
func (b fakeBuckets) Objects(_ context.Context, bucket string) (source.Objects, error) {
	b.c.bucketObjects = append(b.c.bucketObjects, bucket)
	switch bucket {
	case "versioned":
		return &versionedObjects{}, nil
	case "plain":
		return &closeCounted{c: b.c}, nil
	}
	return &pagedObjects{}, nil
}

type versionedObjects struct {
	pagedObjects
	source.Versions
}

type closeCounted struct {
	source.Objects

	c *counts
}

func (o *closeCounted) Close() error {
	o.c.closes++
	return nil
}

// fakeFiles has one file, "a.txt".
type fakeFiles struct {
	source.Files

	c *counts
}

func (f *fakeFiles) List(context.Context, string) ([]source.Entry, error) {
	return []source.Entry{{Path: "a.txt", Size: 3}}, nil
}

func (f *fakeFiles) Close() error {
	f.c.closes++
	return nil
}

// fakeConns holds the saved connections; Target stands for the keyring.
type fakeConns struct {
	c         *counts
	conns     map[string]conn.Connection
	targetErr error
}

func (f fakeConns) Get(id string) (conn.Connection, error) {
	c, ok := f.conns[id]
	if !ok {
		return conn.Connection{}, rpc.Errorf(rpc.KindNotFound, "connection %s not found", id)
	}
	return c, nil
}

func (f fakeConns) Target(_ context.Context, id string) (source.Target, error) {
	f.c.targets++
	if f.targetErr != nil {
		return source.Target{}, f.targetErr
	}
	c := f.conns[id]
	return source.Target{ConnID: id, Provider: fakeProvider{id: c.Provider}, Settings: c.Settings}, nil
}

// testOpener has a connection per provider: "buckets" (BucketsRuntime),
// "paths" (FilesRuntime), "both" (both, addressed by buckets), "none"
// (neither), "bucketsFiles" (buckets in the matrix, only Files), "noRuntime"
// (buckets in the matrix, no runtime) and "lost" (a provider no longer
// registered).
func testOpener(t *testing.T, c *counts, targetErr, openErr, bucketsErr error) *Opener {
	t.Helper()
	sup, uns := source.StatusSupported, source.StatusUnsupported
	kinds := []source.Kind{fakeKind{"kb"}, fakeKind{"kf"}, fakeKind{"k2"}, fakeKind{"kn"}, fakeKind{"kr"}}
	reg, err := source.NewRegistry(kinds,
		fakeProvider{id: "buckets", kind: "kb", buckets: sup, browse: sup},
		fakeProvider{id: "paths", kind: "kf", buckets: uns, browse: sup},
		fakeProvider{id: "both", kind: "k2", buckets: sup, browse: sup},
		fakeProvider{id: "none", kind: "kn", buckets: uns, browse: uns},
		fakeProvider{id: "bucketsFiles", kind: "kf", buckets: sup, browse: uns},
		fakeProvider{id: "noRuntime", kind: "kr", buckets: sup, browse: sup},
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	b := bucketsRuntime{c: c, err: bucketsErr}
	f := filesRuntime{c: c, openErr: openErr}
	for k, rt := range map[source.KindID]source.Runtime{
		"kb": b, "kf": f, "k2": bothRuntime{filesRuntime: f, b: b}, "kn": plainRuntime{},
	} {
		if err := reg.SetRuntime(k, rt); err != nil {
			t.Fatalf("SetRuntime(%s): %v", k, err)
		}
	}
	conns := make(map[string]conn.Connection)
	for _, id := range []string{"buckets", "paths", "both", "none", "bucketsFiles", "noRuntime"} {
		conns[id] = conn.Connection{ID: id, Name: id + " name", Provider: id}
	}
	conns["lost"] = conn.Connection{ID: "lost", Name: "lost name", Provider: "gone"}
	return NewOpener(fakeConns{c: c, conns: conns, targetErr: targetErr}, reg)
}

// errorOf is kind and message of an error, "" for none.
func errorOf(err error) string {
	if err == nil {
		return ""
	}
	e := rpc.AsError(err)
	return e.Kind() + ": " + e.Message
}

func TestOpenerObjects(t *testing.T) {
	errKeyring := rpc.Errorf(rpc.KindAuth, "secret token of \"paths name\" is missing from the keyring")
	tests := []struct {
		name           string
		giveConn       string
		giveBucket     string
		giveTargetErr  error
		giveOpenErr    error
		giveBucketsErr error
		wantErr        string
		wantCounts     counts
	}{
		{name: "connection not found", giveConn: "x", wantErr: "notFound: connection x not found"},
		{name: "unknown provider", giveConn: "lost", giveBucket: "b",
			wantErr: `notFound: unknown provider "gone"`},
		{name: "paths", giveConn: "paths", wantCounts: counts{targets: 1, opens: 1}},
		{name: "paths with a bucket, after opening", giveConn: "paths", giveBucket: "b",
			wantErr:    "invalidParams: the connection has no buckets",
			wantCounts: counts{targets: 1, opens: 1, closes: 1}},
		{name: "paths without the keyring", giveConn: "paths", giveBucket: "b", giveTargetErr: errKeyring,
			wantErr: errorOf(errKeyring), wantCounts: counts{targets: 1}},
		{name: "paths that do not open, errors of Files", giveConn: "paths",
			giveOpenErr: source.ErrNotFound, wantErr: "notFound: not found", wantCounts: counts{targets: 1}},
		{name: "buckets", giveConn: "buckets", giveBucket: "b",
			wantCounts: counts{buckets: 1, bucketObjects: []string{"b"}}},
		{name: "buckets without a bucket", giveConn: "buckets", wantErr: "invalidParams: bucket is required"},
		{name: "buckets that do not open", giveConn: "buckets", giveBucket: "b",
			giveBucketsErr: rpc.Errorf(rpc.KindNetwork, "down"), wantErr: "network: down"},
		{name: "both, by buckets", giveConn: "both", giveBucket: "b",
			wantCounts: counts{buckets: 1, bucketObjects: []string{"b"}}},
		{name: "neither without a bucket", giveConn: "none", wantErr: "invalidParams: bucket is required"},
		{name: "neither", giveConn: "none", giveBucket: "b",
			wantErr: `notImplemented: connection "none name" does not support buckets`},
		{name: "buckets in the matrix of a runtime with files only", giveConn: "bucketsFiles", giveBucket: "b",
			wantErr: `notImplemented: connection "bucketsFiles name" does not support buckets`},
		{name: "buckets in the matrix without a runtime", giveConn: "noRuntime", giveBucket: "b",
			wantErr: `notImplemented: connection "noRuntime name" does not support buckets`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c counts
			o := testOpener(t, &c, tt.giveTargetErr, tt.giveOpenErr, tt.giveBucketsErr)
			objs, err := o.Objects(t.Context(), tt.giveConn, tt.giveBucket)
			if got := errorOf(err); got != tt.wantErr {
				t.Fatalf("Objects(%s, %q) error = %q, want %q", tt.giveConn, tt.giveBucket, got, tt.wantErr)
			}
			if err == nil {
				if objs == nil {
					t.Fatalf("Objects(%s, %q) = nil, want objects", tt.giveConn, tt.giveBucket)
				}
				if err := objs.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				if tt.wantCounts.opens > 0 {
					tt.wantCounts.closes = tt.wantCounts.opens
				}
			}
			if !equalCounts(c, tt.wantCounts) {
				t.Errorf("Objects(%s, %q) counts = %+v, want %+v", tt.giveConn, tt.giveBucket, c, tt.wantCounts)
			}
		})
	}
}

func equalCounts(a, b counts) bool {
	if a.targets != b.targets || a.opens != b.opens || a.closes != b.closes || a.buckets != b.buckets ||
		len(a.bucketObjects) != len(b.bucketObjects) {
		return false
	}
	for i := range a.bucketObjects {
		if a.bucketObjects[i] != b.bucketObjects[i] {
			return false
		}
	}
	return true
}

func TestOpenerBuckets(t *testing.T) {
	tests := []struct {
		name     string
		giveConn string
		wantErr  string
	}{
		{"connection not found", "x", "notFound: connection x not found"},
		{"unknown provider", "lost", `notImplemented: connection "lost name" does not support buckets`},
		{"buckets", "buckets", ""},
		{"both", "both", ""},
		{"paths", "paths", `notImplemented: connection "paths name" does not support buckets`},
		{"neither", "none", `notImplemented: connection "none name" does not support buckets`},
		{"buckets in the matrix without a runtime", "noRuntime",
			`notImplemented: connection "noRuntime name" does not support buckets`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c counts
			o := testOpener(t, &c, nil, nil, nil)
			b, err := o.Buckets(t.Context(), tt.giveConn)
			if got := errorOf(err); got != tt.wantErr {
				t.Fatalf("Buckets(%s) error = %q, want %q", tt.giveConn, got, tt.wantErr)
			}
			if err == nil && b == nil {
				t.Errorf("Buckets(%s) = nil, want buckets", tt.giveConn)
			}
			if c.targets != 0 || c.opens != 0 {
				t.Errorf("Buckets(%s) read the keyring %d times and opened files %d times, want none",
					tt.giveConn, c.targets, c.opens)
			}
		})
	}
}

// pagedObjects lists pages by token: "" is the first, each page's NextToken
// the next; heads answer headErr, or with Exists, exists.
type pagedObjects struct {
	source.Objects

	pages   map[string]source.ObjectPage
	listErr error
	headErr error
	listed  []string
}

func (o *pagedObjects) List(_ context.Context, r source.ListRequest) (source.ObjectPage, error) {
	o.listed = append(o.listed, r.Token)
	if !r.Recursive || r.PageSize != 0 {
		return source.ObjectPage{}, errors.New("not a full recursive listing")
	}
	if o.listErr != nil && r.Token != "" {
		return source.ObjectPage{}, o.listErr
	}
	return o.pages[r.Token], nil
}

func (o *pagedObjects) Head(context.Context, source.ObjectRef, source.ReadOptions) (source.ObjectInfo, error) {
	return source.ObjectInfo{}, o.headErr
}

func (*pagedObjects) Close() error { return nil }

type existerObjects struct {
	pagedObjects

	exists bool
}

func (o *existerObjects) Exists(context.Context, string) (bool, error) { return o.exists, nil }

func twoPages() map[string]source.ObjectPage {
	return map[string]source.ObjectPage{
		"":   {Objects: []source.Object{{Key: "a", Size: 1}, {Key: "b/", Size: 0}}, NextToken: "t1"},
		"t1": {Objects: []source.Object{{Key: "c", Size: 5}}},
	}
}

func TestCount(t *testing.T) {
	errDown := rpc.Errorf(rpc.KindNetwork, "down")
	tests := []struct {
		name      string
		giveObjs  *pagedObjects
		want      source.Usage
		wantErr   string
		wantPages []string
	}{
		{"every page", &pagedObjects{pages: twoPages()}, source.Usage{Objects: 3, Bytes: 6}, "",
			[]string{"", "t1"}},
		{"what was counted before an error", &pagedObjects{pages: twoPages(), listErr: errDown},
			source.Usage{Objects: 2, Bytes: 1}, "network: down", []string{"", "t1"}},
		{"nothing", &pagedObjects{}, source.Usage{}, "", []string{""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Count(t.Context(), tt.giveObjs, "p/")
			if got != tt.want || errorOf(err) != tt.wantErr {
				t.Errorf("Count() = %+v, %q, want %+v, %q", got, errorOf(err), tt.want, tt.wantErr)
			}
			if len(tt.giveObjs.listed) != len(tt.wantPages) {
				t.Errorf("Count() listed pages %q, want %q", tt.giveObjs.listed, tt.wantPages)
			}
		})
	}
}

func TestListAllStopsWhenThePageFails(t *testing.T) {
	objs := &pagedObjects{pages: twoPages()}
	errStop := errors.New("stop")
	var seen int
	err := ListAll(t.Context(), objs, "", func(page []source.Object) error {
		seen += len(page)
		return errStop
	})
	if !errors.Is(err, errStop) || seen != 2 || len(objs.listed) != 1 {
		t.Errorf("ListAll() = %v after %d objects and %d pages, want stop after 2 objects and 1 page",
			err, seen, len(objs.listed))
	}
}

func TestExists(t *testing.T) {
	tests := []struct {
		name     string
		giveObjs source.Objects
		want     bool
		wantErr  string
	}{
		{"head finds it", &pagedObjects{}, true, ""},
		{"head does not", &pagedObjects{headErr: rpc.Errorf(rpc.KindNotFound, "no")}, false, ""},
		{"it needs a key", &pagedObjects{headErr: rpc.Errorf(rpc.KindKeyRequired, "key")}, true, ""},
		{"head fails", &pagedObjects{headErr: rpc.Errorf(rpc.KindAccessDenied, "denied")}, false,
			"accessDenied: denied"},
		{"the storage tells, yes", &existerObjects{exists: true,
			pagedObjects: pagedObjects{headErr: rpc.Errorf(rpc.KindNotFound, "no")}}, true, ""},
		{"the storage tells, no", &existerObjects{}, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Exists(t.Context(), tt.giveObjs, "k")
			if got != tt.want || errorOf(err) != tt.wantErr {
				t.Errorf("Exists() = %v, %q, want %v, %q", got, errorOf(err), tt.want, tt.wantErr)
			}
		})
	}
}

func TestOpenerPerCall(t *testing.T) {
	tests := []struct {
		name           string
		giveConn       string
		giveBucket     string
		giveOpenErr    error
		wantErr        string
		wantObjectsErr string
		wantAddressing source.Addressing
		wantCounts     counts
	}{
		{name: "connection not found", giveConn: "x", wantErr: "notFound: connection x not found"},
		{name: "unknown provider", giveConn: "lost", wantErr: `notFound: unknown provider "gone"`},
		{name: "paths: checked once, then opened on every call", giveConn: "paths",
			wantAddressing: source.AddressingPaths, wantCounts: counts{targets: 1, opens: 3, closes: 3}},
		{name: "paths that do not open, errors of Files", giveConn: "paths", giveOpenErr: source.ErrNotFound,
			wantErr: "notFound: not found", wantCounts: counts{targets: 1}},
		{name: "paths with a bucket, after the check", giveConn: "paths", giveBucket: "b",
			wantAddressing: source.AddressingPaths, wantObjectsErr: "invalidParams: the connection has no buckets",
			wantCounts: counts{targets: 1, opens: 1, closes: 1}},
		{name: "buckets", giveConn: "buckets", giveBucket: "b", wantAddressing: source.AddressingBuckets,
			wantCounts: counts{targets: 1, buckets: 1, bucketObjects: []string{"b"}}},
		{name: "buckets without a bucket", giveConn: "buckets", wantAddressing: source.AddressingBuckets,
			wantCounts: counts{targets: 1, buckets: 1}, wantObjectsErr: "invalidParams: bucket is required"},
		{name: "neither without a bucket", giveConn: "none", wantAddressing: source.AddressingNone,
			wantObjectsErr: "invalidParams: bucket is required"},
		{name: "neither", giveConn: "none", giveBucket: "b", wantAddressing: source.AddressingNone,
			wantObjectsErr: `notImplemented: connection "none name" does not support buckets`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c counts
			o := testOpener(t, &c, nil, tt.giveOpenErr, nil)
			pc, err := o.PerCall(t.Context(), tt.giveConn)
			if got := errorOf(err); got != tt.wantErr {
				t.Fatalf("PerCall(%s) error = %q, want %q", tt.giveConn, got, tt.wantErr)
			}
			if err == nil {
				if got := pc.Addressing(); got != tt.wantAddressing {
					t.Errorf("PerCall(%s).Addressing() = %q, want %q", tt.giveConn, got, tt.wantAddressing)
				}
				objs, err := pc.Objects(t.Context(), tt.giveBucket)
				if got := errorOf(err); got != tt.wantObjectsErr {
					t.Fatalf("Objects(%q) error = %q, want %q", tt.giveBucket, got, tt.wantObjectsErr)
				}
				if err == nil {
					for range 2 {
						_, _ = objs.List(t.Context(), source.ListRequest{Recursive: true})
					}
					if err := objs.Close(); err != nil {
						t.Fatalf("Close: %v", err)
					}
				}
			}
			if !equalCounts(c, tt.wantCounts) {
				t.Errorf("PerCall(%s) counts = %+v, want %+v", tt.giveConn, c, tt.wantCounts)
			}
		})
	}
}

func TestOpenerVersions(t *testing.T) {
	notVersioned := `notImplemented: connection "buckets name" does not support versioning`
	tests := []struct {
		name       string
		giveConn   string
		giveBucket string
		wantErr    string
		wantCounts counts
	}{
		{name: "connection not found", giveConn: "x", giveBucket: "versioned",
			wantErr: "notFound: connection x not found"},
		{name: "unknown provider", giveConn: "lost", giveBucket: "versioned",
			wantErr: `notImplemented: connection "lost name" does not support versioning`},
		{name: "paths, not opened", giveConn: "paths", giveBucket: "versioned",
			wantErr: `notImplemented: connection "paths name" does not support versioning`},
		{name: "neither", giveConn: "none", giveBucket: "versioned",
			wantErr: `notImplemented: connection "none name" does not support versioning`},
		{name: "versioned", giveConn: "buckets", giveBucket: "versioned",
			wantCounts: counts{buckets: 1, bucketObjects: []string{"versioned"}}},
		{name: "without versions, closed", giveConn: "buckets", giveBucket: "plain", wantErr: notVersioned,
			wantCounts: counts{buckets: 1, closes: 1, bucketObjects: []string{"plain"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c counts
			o := testOpener(t, &c, nil, nil, nil)
			v, err := o.Versions(t.Context(), tt.giveConn, tt.giveBucket)
			if got := errorOf(err); got != tt.wantErr {
				t.Fatalf("Versions(%s, %q) error = %q, want %q", tt.giveConn, tt.giveBucket, got, tt.wantErr)
			}
			if err == nil && v == nil {
				t.Errorf("Versions(%s, %q) = nil, want versions", tt.giveConn, tt.giveBucket)
			}
			if !equalCounts(c, tt.wantCounts) {
				t.Errorf("Versions(%s, %q) counts = %+v, want %+v", tt.giveConn, tt.giveBucket, c, tt.wantCounts)
			}
		})
	}
}

// The refusal names the feature the method needs, for clients to show.
func TestFeatureUnsupportedError(t *testing.T) {
	e := FeatureUnsupportedError("dir", source.FeatureVersioning)
	if e.Kind() != rpc.KindNotImplemented || e.Data.Detail != DetailFeatureUnsupported ||
		e.Message != `connection "dir" does not support versioning` {
		t.Errorf("FeatureUnsupportedError() = %+v (%+v), want notImplemented/%s naming the connection",
			e, e.Data, DetailFeatureUnsupported)
	}
	b, err := json.Marshal(e.Data)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	want := `{"kind":"notImplemented","detail":"featureUnsupported","params":{"feature":"versioning"}}`
	if string(b) != want {
		t.Errorf("data = %s, want %s", b, want)
	}
}
