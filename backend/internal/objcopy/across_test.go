package objcopy

import (
	"context"
	"slices"
	"testing"
	"time"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// acrossDest is the storage of another connection: Copy reads from.
type acrossDest struct {
	*fakeStorage

	from    *fakeStorage
	folders []string
}

func newAcrossDest(from *fakeStorage, buckets map[string][]string) *acrossDest {
	return &acrossDest{fakeStorage: newFakeStorage(buckets), from: from}
}

func (d *acrossDest) Copy(
	_ context.Context, src, dst source.BucketObject, opts CopyOptions,
) (source.Copied, error) {
	d.from.mu.Lock()
	size, ok := d.from.buckets[src.Bucket][src.Ref.Key]
	info := source.ObjectInfo{Key: src.Ref.Key, Size: size}
	if d.from.locked[src.Ref.Key] {
		until := time.Now().Add(time.Hour)
		info.LockMode, info.RetainUntil = "GOVERNANCE", &until
	}
	d.from.mu.Unlock()
	if !ok {
		return source.Copied{}, rpc.Errorf(rpc.KindNotFound, "no %s", src.Ref.Key)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.buckets[dst.Bucket][dst.Ref.Key]; exists && opts.IfAbsent {
		return source.Copied{}, source.ErrExists
	}
	if d.buckets[dst.Bucket] == nil {
		d.buckets[dst.Bucket] = make(map[string]int64)
	}
	d.buckets[dst.Bucket][dst.Ref.Key] = size
	d.copies = append(d.copies, src.Bucket+"/"+src.Ref.Key+" → "+dst.Bucket+"/"+dst.Ref.Key)
	return source.Copied{Source: info}, nil
}

func (d *acrossDest) CreateFolder(_ context.Context, bucket, prefix string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.folders = append(d.folders, bucket+"/"+prefix)
	return nil
}

// pathSource is a source with folders of its own.
type pathSource struct {
	*fakeStorage

	removed []string
}

func (p *pathSource) RemoveEmptyFolders(_ context.Context, _ string, prefixes []string) error {
	p.removed = append(p.removed, prefixes...)
	return nil
}

// ValidateKey takes any key: the keys of a source are not checked.
func (p *pathSource) ValidateKey(string) error { return nil }

func TestStartAcross(t *testing.T) {
	src := newFakeStorage(map[string][]string{"b": {"dir/a", "dir/sub/x", "other"}})
	dst := newAcrossDest(src, map[string][]string{"b": {"keep"}})
	m := NewManager(nil)
	defer m.Shutdown()
	// The same bucket and folder of another connection is another folder.
	r := withDestConn(request(ModeCopy, []string{"dir/a"}, []string{"dir/sub/"}, "dir/"), "c2")
	res, err := m.StartAcross(t.Context(), src, dst, r)
	if err != nil {
		t.Fatalf("StartAcross(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.State != StateDone || c.Copied != 2 || c.Failed != 0 || c.DestConnID != "c2" {
		t.Fatalf("copy = %+v", c)
	}
	if got, want := dst.keys("b"), []string{"dir/a", "dir/sub/x", "keep"}; !slices.Equal(got, want) {
		t.Errorf("destination keys = %q, want %q", got, want)
	}
	if got, want := src.keys("b"), []string{"dir/a", "dir/sub/x", "other"}; !slices.Equal(got, want) {
		t.Errorf("source keys = %q, want %q", got, want)
	}
	if len(src.copies) != 0 {
		t.Errorf("the source copied %q itself", src.copies)
	}
}

func TestStartAcrossMove(t *testing.T) {
	src := newFakeStorage(map[string][]string{"b": {"dir/a", "dir/b"}})
	src.locked["dir/b"] = true
	dst := newAcrossDest(src, nil)
	m := NewManager(nil)
	defer m.Shutdown()
	r := withDestConn(request(ModeMove, []string{"dir/a", "dir/b"}, nil, "out/"), "c2")
	r.DestBucket = "d"
	res, err := m.StartAcross(t.Context(), src, dst, r)
	if err != nil {
		t.Fatalf("StartAcross(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.Copied != 2 || c.Deleted != 1 || c.Failed != 1 {
		t.Fatalf("move = %+v, want both copied, the unlocked one deleted", c)
	}
	if got, want := src.keys("b"), []string{"dir/b"}; !slices.Equal(got, want) {
		t.Errorf("source keys = %q, want %q", got, want)
	}
	if got, want := dst.keys("d"), []string{"out/a", "out/b"}; !slices.Equal(got, want) {
		t.Errorf("destination keys = %q, want %q", got, want)
	}
}

func TestStartAcrossConflicts(t *testing.T) {
	src := newFakeStorage(map[string][]string{"b": {"dir/a", "dir/b"}})
	dst := newAcrossDest(src, map[string][]string{"b": {"out/a"}})
	m := NewManager(nil)
	defer m.Shutdown()
	r := withDestConn(request(ModeCopy, []string{"dir/a", "dir/b"}, nil, "out/"), "c2")
	res, err := m.StartAcross(t.Context(), src, dst, r)
	if err != nil {
		t.Fatalf("StartAcross(ask): %v", err)
	}
	if res.Copy != nil || !slices.Equal(res.Conflicts, []string{"out/a"}) {
		t.Fatalf("StartAcross(ask) = %+v, want the conflict and no copy", res)
	}
	r.OnConflict = string(conflict.Skip)
	res, err = m.StartAcross(t.Context(), src, dst, r)
	if err != nil {
		t.Fatalf("StartAcross(skip): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.Copied != 1 || c.Skipped != 1 || !slices.Equal(dst.copies, []string{"b/dir/b → b/out/b"}) {
		t.Errorf("copy = %+v, copies %q", c, dst.copies)
	}
}

// Folders of a storage with paths are made before the files and, after a
// move, removed from the source once empty.
func TestStartAcrossFromPaths(t *testing.T) {
	src := &pathSource{fakeStorage: newFakeStorage(map[string][]string{"": {"dir/sub/", "dir/sub/x"}})}
	dst := newAcrossDest(src.fakeStorage, nil)
	m := NewManager(nil)
	defer m.Shutdown()
	r := withDestConn(noBuckets(request(ModeMove, nil, []string{"dir/sub/"}, "out/")), "c2")
	r.DestBucket = "d"
	res, err := m.StartAcross(t.Context(), src, dst, r)
	if err != nil {
		t.Fatalf("StartAcross(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.Total != 1 || c.Copied != 1 || c.Deleted != 1 || c.Failed != 0 {
		t.Fatalf("move = %+v", c)
	}
	if !slices.Equal(dst.folders, []string{"d/out/sub/"}) || !slices.Equal(dst.keys("d"), []string{"out/sub/x"}) {
		t.Errorf("destination folders %q, keys %q", dst.folders, dst.keys("d"))
	}
	if !slices.Equal(src.removed, []string{"dir/sub/"}) {
		t.Errorf("removed source folders %q, want dir/sub/", src.removed)
	}
}

// A key of a bucket that is no path as it stands is not written into a
// storage with paths: the file would get another name.
func TestStartAcrossIntoPaths(t *testing.T) {
	src := newFakeStorage(map[string][]string{"b": {"dir/a", "dir/x//y", "dir/./z"}})
	dst := newAcrossDest(src, nil)
	m := NewManager(nil)
	defer m.Shutdown()
	r := intoPaths(request(ModeCopy, []string{"dir/a", "dir/x//y", "dir/./z"}, nil, "out"))
	res, err := m.StartAcross(t.Context(), src, dst, r)
	if err != nil {
		t.Fatalf("StartAcross(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.Copied != 1 || c.Failed != 2 {
		t.Fatalf("copy = %+v", c)
	}
	for _, f := range c.Errors {
		if f.Detail != ProblemKeyNotPath {
			t.Errorf("failure %+v, want %s", f, ProblemKeyNotPath)
		}
	}
	if got := dst.keys(""); !slices.Equal(got, []string{"out/a"}) {
		t.Errorf("destination keys = %q, want out/a", got)
	}
}

func TestStartTellsTheSides(t *testing.T) {
	st := newFakeStorage(map[string][]string{"b": {"dir/a"}})
	m := NewManager(nil)
	defer m.Shutdown()
	across := withDestConn(request(ModeCopy, []string{"dir/a"}, nil, "out/"), "c2")
	if _, err := m.Start(t.Context(), st, across); rpc.AsError(err).Kind() != rpc.KindInvalidParams {
		t.Errorf("Start(another connection) = %v, want invalidParams", err)
	}
	within := request(ModeCopy, []string{"dir/a"}, nil, "out/")
	if _, err := m.StartAcross(t.Context(), st, st, within); rpc.AsError(err).Kind() != rpc.KindInvalidParams {
		t.Errorf("StartAcross(one connection) = %v, want invalidParams", err)
	}
}
