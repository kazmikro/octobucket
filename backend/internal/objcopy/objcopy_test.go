package objcopy

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
)

func wait(t *testing.T, m *Manager, id string) Copy {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, c := range m.List() {
			if c.ID == id && c.State != StateRunning {
				return c
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("copy %s did not finish", id)
	return Copy{}
}

func request(mode Mode, keys, prefixes []string, destPrefix string) Request {
	return Request{
		ConnID: "c", Bucket: "b", Prefix: "dir/", Keys: keys, Prefixes: prefixes,
		DestBucket: "b", DestPrefix: destPrefix, Mode: mode,
	}
}

func withDestConn(r Request, connID string) Request {
	r.DestConnID = connID
	return r
}

func TestCopyKeepsPathsRelativeToTheFolder(t *testing.T) {
	st := newFakeStorage(map[string][]string{
		"b": {"dir/a.txt", "dir/sub/", "dir/sub/x", "dir/sub/deep/y", "dir/skip", "other"},
	})
	m := NewManager(nil)
	defer m.Shutdown()
	r := request(ModeCopy, []string{"dir/a.txt"}, []string{"dir/sub/"}, "out")
	r.DestBucket = "b2"
	res, err := m.Start(t.Context(), st, r)
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.State != StateDone || c.Total != 4 || c.Copied != 4 || c.Failed != 0 {
		t.Fatalf("copy = %+v, want state %s with 4 total, 4 copied, none failed", c, StateDone)
	}
	want := []string{"out/a.txt", "out/sub/", "out/sub/deep/y", "out/sub/x"}
	if diff := cmp.Diff(want, st.keys("b2")); diff != "" {
		t.Errorf("destination keys mismatch (-want +got):\n%s", diff)
	}
	if got := st.keys("b"); len(got) != 6 {
		t.Errorf("source keys after a copy = %q, want the 6 it had", got)
	}
}

func TestConflicts(t *testing.T) {
	source := []string{"dir/a", "dir/b", "dir/sub/", "dir/sub/c"}
	existing := []string{"out/b", "out/sub/", "out/sub/c"}
	tests := []struct {
		name          string
		givePolicy    conflict.Policy
		wantStarted   bool
		wantConflicts []string
		wantCopies    int
		wantSkipped   int
	}{
		{
			name:          "ask",
			givePolicy:    conflict.Ask,
			wantConflicts: []string{"out/b", "out/sub/c"},
		},
		{
			// The existing folder marker is no conflict and is left alone.
			name:          "skip",
			givePolicy:    conflict.Skip,
			wantStarted:   true,
			wantConflicts: []string{"out/b", "out/sub/c"},
			wantCopies:    1,
			wantSkipped:   3,
		},
		{
			name:          "replace",
			givePolicy:    conflict.Replace,
			wantStarted:   true,
			wantConflicts: []string{"out/b", "out/sub/c"},
			wantCopies:    3,
			wantSkipped:   1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newFakeStorage(map[string][]string{"b": append(slices.Clone(source), existing...)})
			m := NewManager(nil)
			defer m.Shutdown()
			r := request(ModeCopy, []string{"dir/a", "dir/b"}, []string{"dir/sub/"}, "out/")
			r.OnConflict = string(tt.givePolicy)
			res, err := m.Start(t.Context(), st, r)
			if err != nil {
				t.Fatalf("Start(%s): %v", tt.givePolicy, err)
			}
			if diff := cmp.Diff(tt.wantConflicts, res.Conflicts); diff != "" {
				t.Errorf("Start(%s).Conflicts mismatch (-want +got):\n%s", tt.givePolicy, diff)
			}
			if got := res.Copy != nil; got != tt.wantStarted {
				t.Fatalf("Start(%s) started a copy = %v, want %v", tt.givePolicy, got, tt.wantStarted)
			}
			if res.Copy == nil {
				return
			}
			c := wait(t, m, res.Copy.ID)
			if c.Copied != tt.wantCopies || c.Skipped != tt.wantSkipped {
				t.Errorf("copied, skipped = %d, %d, want %d, %d",
					c.Copied, c.Skipped, tt.wantCopies, tt.wantSkipped)
			}
		})
	}
}

func TestMoveDeletesOnlyWhatWasCopied(t *testing.T) {
	st := newFakeStorage(map[string][]string{
		"b": {"dir/ok1", "dir/ok2", "dir/denied", "dir/locked"},
	})
	st.failing["dir/denied"] = true
	st.locked["dir/locked"] = true
	m := NewManager(nil)
	defer m.Shutdown()
	r := request(ModeMove, nil, nil, "out/")
	r.Keys = []string{"dir/ok1", "dir/ok2", "dir/denied", "dir/locked", "dir/gone"}
	res, err := m.Start(t.Context(), st, r)
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.State != StateDone || c.Copied != 3 || c.Deleted != 2 || c.Failed != 3 {
		t.Fatalf("move = %+v, want state %s with 3 copied, 2 deleted, 3 failed", c, StateDone)
	}
	details := make(map[string]string, len(c.Errors))
	for _, f := range c.Errors {
		details[f.Key] = f.Kind + "/" + f.Detail
	}
	want := map[string]string{
		"dir/denied": rpc.KindAccessDenied + "/",
		"dir/locked": rpc.KindLocked + "/" + s3x.LockedGovernance,
		"dir/gone":   rpc.KindNotFound + "/",
	}
	if diff := cmp.Diff(want, details); diff != "" {
		t.Errorf("move errors by key mismatch (-want +got):\n%s", diff)
	}
	var deleted []string
	for _, d := range st.deletes {
		deleted = append(deleted, d...)
	}
	slices.Sort(deleted)
	if diff := cmp.Diff([]string{"dir/ok1", "dir/ok2"}, deleted); diff != "" {
		t.Errorf("deleted keys mismatch (-want +got):\n%s", diff)
	}
	wantKeys := []string{"dir/denied", "dir/locked", "out/locked", "out/ok1", "out/ok2"}
	if diff := cmp.Diff(wantKeys, st.keys("b")); diff != "" {
		t.Errorf("bucket keys after the move mismatch (-want +got):\n%s", diff)
	}
}

// The sources a move cannot delete are failures of their own, of the kind
// the storage gives them (none: internal), with the code as the detail.
func TestMoveClassifiesWhatItCannotDelete(t *testing.T) {
	st := newFakeStorage(map[string][]string{"b": {"dir/denied", "dir/odd", "dir/ok"}})
	st.undeletable["dir/denied"] = source.DeleteFailure{Code: "AccessDenied", Kind: rpc.KindAccessDenied}
	st.undeletable["dir/odd"] = source.DeleteFailure{Code: "InternalError"}
	m := NewManager(nil)
	defer m.Shutdown()
	r := request(ModeMove, []string{"dir/denied", "dir/odd", "dir/ok"}, nil, "out/")
	res, err := m.Start(t.Context(), st, r)
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.State != StateDone || c.Copied != 3 || c.Deleted != 1 || c.Failed != 2 {
		t.Fatalf("move = %+v, want state %s with 3 copied, 1 deleted and 2 failed", c, StateDone)
	}
	got := make(map[string]Failure, len(c.Errors))
	for _, f := range c.Errors {
		got[f.Key] = f
	}
	want := map[string]Failure{
		"dir/denied": {Key: "dir/denied", Kind: rpc.KindAccessDenied, Detail: "AccessDenied",
			Message: "refused dir/denied"},
		"dir/odd": {Key: "dir/odd", Kind: rpc.KindInternal, Detail: "InternalError",
			Message: "refused dir/odd"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("move errors by key mismatch (-want +got):\n%s", diff)
	}
}

// A Delete that fails as a whole fails the sources it did not get to with
// its error.
func TestMoveReportsAFailedDelete(t *testing.T) {
	st := newFakeStorage(map[string][]string{"b": {"dir/broken"}})
	st.deleteErr["dir/broken"] = rpc.Errorf(rpc.KindNetwork, "connection reset")
	m := NewManager(nil)
	defer m.Shutdown()
	res, err := m.Start(t.Context(), st, request(ModeMove, []string{"dir/broken"}, nil, "out/"))
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	want := []Failure{{Key: "dir/broken", Kind: rpc.KindNetwork, Message: "connection reset"}}
	if c.State != StateDone || c.Copied != 1 || c.Deleted != 0 || c.Failed != 1 {
		t.Fatalf("move = %+v, want state %s with 1 copied and 1 failed", c, StateDone)
	}
	if diff := cmp.Diff(want, c.Errors); diff != "" {
		t.Errorf("move errors mismatch (-want +got):\n%s", diff)
	}
}

// A destination that refuses writes refuses the copy before anything is
// listed or copied; a source that does is only read from.
func TestCopyIntoABucketThatRefusesWrites(t *testing.T) {
	refusal := &source.WritesRefusedError{
		Err: rpc.Errorf(rpc.KindConflict, "emptied").WithDetail("emptying"),
	}
	st := newFakeStorage(map[string][]string{"b": {"dir/a"}, "b2": {}})
	st.writes = map[string]error{"b2": refusal}
	m := NewManager(nil)
	defer m.Shutdown()
	r := request(ModeMove, []string{"dir/a"}, nil, "out/")
	r.DestBucket = "b2"
	if res, err := m.Start(t.Context(), st, r); rpc.AsError(err).Data.Detail != "emptying" || res.Copy != nil {
		t.Errorf("Start() into a refusing bucket = %+v, %v; want the refusal", res, err)
	}
	if len(m.List()) != 0 || len(st.keys("b2")) != 0 || len(st.keys("b")) != 1 {
		t.Errorf("after a refused start: copies %v, b2 %v, b %v; want nothing changed",
			m.List(), st.keys("b2"), st.keys("b"))
	}

	st.writes = map[string]error{"b": refusal}
	r.Mode = ModeCopy
	res, err := m.Start(t.Context(), st, r)
	if err != nil {
		t.Fatalf("Start() out of a refusing bucket: %v", err)
	}
	if c := wait(t, m, res.Copy.ID); c.State != StateDone || c.Copied != 1 {
		t.Errorf("copy out of a refusing bucket = %+v, want done with 1 copied", c)
	}
}

// The rules of keys and deletes are the storage's: one that has none copies
// a key of any length and moves what another storage would keep.
func TestStorageRulesAreOptional(t *testing.T) {
	long := "dir/" + strings.Repeat("k", 1100)
	tests := []struct {
		name        string
		giveBare    bool
		wantDeleted int
		wantFailed  map[string]string
	}{
		{name: "with rules", wantFailed: map[string]string{
			long: rpc.KindValidation, "dir/locked": rpc.KindLocked}},
		{name: "without", giveBare: true, wantDeleted: 2, wantFailed: map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeStorage(map[string][]string{"b": {long, "dir/locked"}})
			fake.locked["dir/locked"] = true
			var st Storage = fake
			if tt.giveBare {
				st = bareStorage{f: fake}
			}
			m := NewManager(nil)
			defer m.Shutdown()
			res, err := m.Start(t.Context(), st, request(ModeMove, []string{long, "dir/locked"}, nil, "out/"))
			if err != nil {
				t.Fatalf("Start(): %v", err)
			}
			c := wait(t, m, res.Copy.ID)
			failed := make(map[string]string, len(c.Errors))
			for _, f := range c.Errors {
				failed[f.Key] = f.Kind
			}
			if diff := cmp.Diff(tt.wantFailed, failed); diff != "" {
				t.Errorf("move failures mismatch (-want +got):\n%s", diff)
			}
			if c.Deleted != tt.wantDeleted {
				t.Errorf("move deleted = %d, want %d", c.Deleted, tt.wantDeleted)
			}
		})
	}
}

func TestMoveRefusesToCopyOntoTheSelection(t *testing.T) {
	st := newFakeStorage(map[string][]string{"b": {"dir/a", "dir/dir/a"}})
	m := NewManager(nil)
	defer m.Shutdown()
	r := request(ModeMove, []string{"dir/a"}, []string{"dir/dir/"}, "")
	_, err := m.Start(t.Context(), st, r)
	if err == nil {
		t.Fatalf("Start(move onto the selection) = nil error, want detail %s", ProblemOverlap)
	}
	if e := rpc.AsError(err); e.Data.Detail != ProblemOverlap {
		t.Errorf("Start(move onto the selection) = %v, want detail %s", err, ProblemOverlap)
	}
	if len(st.copies) != 0 {
		t.Errorf("copies after a refused move = %q, want none", st.copies)
	}
}

func TestCancelStopsAndKeepsTheCounts(t *testing.T) {
	synctest.Test(t, testCancelStopsAndKeepsTheCounts)
}

func testCancelStopsAndKeepsTheCounts(t *testing.T) {
	keys := make([]string, 0, 50)
	for i := range 50 {
		keys = append(keys, "dir/"+strings.Repeat("k", i+1))
	}
	st := newFakeStorage(map[string][]string{"b": keys})
	st.block = make(chan struct{})
	var (
		mu    sync.Mutex
		notes []Copy
	)
	m := NewManager(func(_ string, p any) {
		mu.Lock()
		defer mu.Unlock()
		c, ok := p.(Copy)
		if !ok {
			t.Errorf("notification %T, want Copy", p)
			return
		}
		notes = append(notes, c)
	}, WithProgressInterval(time.Nanosecond))
	defer m.Shutdown()
	res, err := m.Start(t.Context(), st, request(ModeMove, keys, nil, "out/"))
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	// Let exactly three copies through, then cancel the rest.
	for range 3 {
		st.block <- struct{}{}
	}
	synctest.Wait()
	if !slices.ContainsFunc(m.List(), func(c Copy) bool { return c.Copied == 3 }) {
		t.Fatalf("List() after three copies are let through = %+v, want one with 3 copied",
			m.List())
	}
	if err := m.Cancel(res.Copy.ID); err != nil {
		t.Fatalf("Cancel(%s): %v", res.Copy.ID, err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.State != StateCanceled || c.Copied != 3 || c.Deleted != 3 || c.Failed != 0 {
		t.Fatalf("canceled copy = %+v, want state %s with 3 copied, 3 deleted, none failed",
			c, StateCanceled)
	}
	if err := m.Cancel(res.Copy.ID); err == nil || rpc.AsError(err).Kind() != rpc.KindConflict {
		t.Errorf("Cancel(%s) of a finished copy = %v, want a conflict", res.Copy.ID, err)
	}
	mu.Lock()
	last := notes[len(notes)-1]
	mu.Unlock()
	if last.State != StateCanceled || last.Finished == nil {
		t.Errorf("last notification = %+v, want state %s with a finish time", last, StateCanceled)
	}
}

// stoppingStorage tells when a copy or a delete has begun and holds it:
// a copy until its context ends, a delete until release is closed.
type stoppingStorage struct {
	*fakeStorage

	copying  chan struct{}
	deleting chan struct{}
	release  chan struct{}
}

func (s stoppingStorage) Copy(
	ctx context.Context, src, dst source.BucketObject, opts CopyOptions,
) (source.Copied, error) {
	copied, err := s.fakeStorage.Copy(ctx, src, dst, opts)
	if s.copying != nil {
		s.copying <- struct{}{}
		<-ctx.Done()
	}
	return copied, err
}

func (s stoppingStorage) DeleteCopied(ctx context.Context, bucket string, info source.ObjectInfo) error {
	if s.deleting != nil {
		s.deleting <- struct{}{}
		<-s.release
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return s.fakeStorage.DeleteCopied(ctx, bucket, info)
}

// A move stopped after an object was copied keeps its source: the object is
// in both places, and that is no failure.
func TestStoppedMoveKeepsTheCopiedSource(t *testing.T) {
	st := stoppingStorage{
		fakeStorage: newFakeStorage(map[string][]string{"b": {"dir/a"}}),
		copying:     make(chan struct{}),
	}
	m := NewManager(nil)
	defer m.Shutdown()
	res, err := m.Start(t.Context(), st, request(ModeMove, []string{"dir/a"}, nil, "out/"))
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	<-st.copying
	if err := m.Cancel(res.Copy.ID); err != nil {
		t.Fatalf("Cancel(): %v", err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.State != StateCanceled || c.Copied != 1 || c.Kept != 1 || c.Deleted != 0 || c.Failed != 0 {
		t.Errorf("stopped move = %+v, want canceled with 1 copied, 1 kept, none deleted or failed", c)
	}
	if want := []string{"dir/a", "out/a"}; !slices.Equal(st.keys("b"), want) {
		t.Errorf("keys = %q, want %q", st.keys("b"), want)
	}
}

// A delete under way when the move is stopped is finished, so its outcome
// is known.
func TestStoppedMoveFinishesAStartedDelete(t *testing.T) {
	st := stoppingStorage{
		fakeStorage: newFakeStorage(map[string][]string{"b": {"dir/a"}}),
		deleting:    make(chan struct{}),
		release:     make(chan struct{}),
	}
	m := NewManager(nil)
	defer m.Shutdown()
	res, err := m.Start(t.Context(), st, request(ModeMove, []string{"dir/a"}, nil, "out/"))
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	<-st.deleting
	if err := m.Cancel(res.Copy.ID); err != nil {
		t.Fatalf("Cancel(): %v", err)
	}
	close(st.release)
	c := wait(t, m, res.Copy.ID)
	if c.State != StateCanceled || c.Copied != 1 || c.Deleted != 1 || c.Kept != 0 || c.Failed != 0 {
		t.Errorf("stopped move = %+v, want canceled with 1 copied and deleted, none kept or failed", c)
	}
	if want := []string{"out/a"}; !slices.Equal(st.keys("b"), want) {
		t.Errorf("keys = %q, want %q", st.keys("b"), want)
	}
}
