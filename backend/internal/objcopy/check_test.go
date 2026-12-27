package objcopy

import (
	"context"
	"slices"
	"testing"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

func TestCheck(t *testing.T) {
	tests := []struct {
		name       string
		give       Request
		wantDetail string
		wantKind   string
		wantDest   string
	}{
		{name: "normalized", give: request(ModeCopy, []string{"dir/a"}, nil, "/out"),
			wantDest: "/out/"},
		{name: "bucket root", give: request(ModeCopy, []string{"dir/a"}, nil, ""), wantDest: ""},
		{name: "nothing", give: request(ModeCopy, nil, nil, "out/"),
			wantKind: rpc.KindValidation, wantDetail: ProblemNothing},
		{name: "same folder", give: request(ModeMove, []string{"dir/a"}, nil, "dir"),
			wantKind: rpc.KindValidation, wantDetail: ProblemSameFolder},
		{name: "into itself", give: request(ModeCopy, nil, []string{"dir/sub/"}, "dir/sub/x/"),
			wantKind: rpc.KindValidation, wantDetail: ProblemIntoItself},
		{name: "into itself exactly", give: request(ModeMove, nil, []string{"dir/sub/"}, "dir/sub"),
			wantKind: rpc.KindValidation, wantDetail: ProblemIntoItself},
		{name: "next to itself", give: request(ModeCopy, nil, []string{"dir/sub/"}, "dir/subway/"),
			wantDest: "dir/subway/"},
		{name: "a key outside the folder", give: request(ModeCopy, []string{"other/a"}, nil, "out/"),
			wantKind: rpc.KindInvalidParams},
		{name: "a prefix without a slash", give: request(ModeCopy, nil, []string{"dir/sub"}, "out/"),
			wantKind: rpc.KindInvalidParams},
		{name: "mode", give: request("sync", []string{"dir/a"}, nil, "out/"),
			wantKind: rpc.KindInvalidParams},
		{name: "another connection", give: withDestConn(request(ModeCopy, []string{"dir/a"}, nil, "out/"), "c2"),
			wantDest: "out/"},
		{name: "the same folder in another connection",
			give: withDestConn(request(ModeCopy, nil, []string{"dir/sub/"}, "dir/sub/x"), "c2"), wantDest: "dir/sub/x/"},
		{name: "the same connection", give: withDestConn(request(ModeCopy, []string{"dir/a"}, nil, "out/"), "c"),
			wantDest: "out/"},
		{name: "typed", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "out/sub")), wantDest: "out/sub/"},
		{name: "typed root", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "")), wantDest: ""},
		{name: "typed with a leading slash", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "/out")),
			wantKind: rpc.KindValidation, wantDetail: ProblemDestLeadingSlash},
		{name: "typed slash", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "/")),
			wantKind: rpc.KindValidation, wantDetail: ProblemDestLeadingSlash},
		{name: "typed with a double slash", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "out//sub")),
			wantKind: rpc.KindValidation, wantDetail: ProblemDestEmptyElement},
		{name: "typed ending in a double slash", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "out//")),
			wantKind: rpc.KindValidation, wantDetail: ProblemDestEmptyElement},
		{name: "typed with a dot", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "./out")),
			wantKind: rpc.KindValidation, wantDetail: ProblemDestDotElement},
		{name: "typed with two dots", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "out/../x/")),
			wantKind: rpc.KindValidation, wantDetail: ProblemDestDotElement},
		{name: "typed dots in a name", give: typed(request(ModeCopy, []string{"dir/a"}, nil, "out/..x/")),
			wantDest: "out/..x/"},
		{name: "typed without buckets", give: typed(noBuckets(request(ModeCopy, []string{"dir/a"}, nil, "/out"))),
			wantKind: rpc.KindValidation, wantDetail: ProblemDestLeadingSlash},
		{name: "typed dot without buckets", give: typed(noBuckets(request(ModeCopy, []string{"dir/a"}, nil, "x/../out"))),
			wantKind: rpc.KindValidation, wantDetail: ProblemDestDotElement},
		{name: "listed dot without buckets", give: noBuckets(request(ModeCopy, []string{"dir/a"}, nil, "x/../out")),
			wantKind: rpc.KindInvalidParams},
		{name: "into a connection without buckets", give: intoPaths(request(ModeCopy, []string{"dir/a"}, nil, "out")),
			wantDest: "out/"},
		{name: "into a bucket of a connection without buckets",
			give:     withDestBucket(intoPaths(request(ModeCopy, []string{"dir/a"}, nil, "out")), "b"),
			wantKind: rpc.KindInvalidParams},
		{name: "listed dot in a connection without buckets",
			give: intoPaths(request(ModeCopy, []string{"dir/a"}, nil, "x/../out")), wantKind: rpc.KindInvalidParams},
		{name: "literal source keys into a connection without buckets",
			give: intoPaths(request(ModeCopy, []string{"dir/../a"}, nil, "out")), wantDest: "out/"},
		{name: "from a connection without buckets into a bucket",
			give:     withDestConn(withDestBucket(noBuckets(request(ModeCopy, []string{"dir/a"}, nil, "out")), "b"), "c2"),
			wantDest: "out/"},
		{name: "from a connection without buckets without a destination bucket",
			give:     withDestConn(noBuckets(request(ModeCopy, []string{"dir/a"}, nil, "out")), "c2"),
			wantKind: rpc.KindInvalidParams},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Check(tt.give)
			if tt.wantKind == "" {
				if err != nil {
					t.Fatalf("Check(): %v", err)
				}
				if got.DestPrefix != tt.wantDest {
					t.Errorf("Check().DestPrefix = %q, want %q", got.DestPrefix, tt.wantDest)
				}
				return
			}
			if err == nil {
				t.Fatalf("Check() = nil error, want %s/%s", tt.wantKind, tt.wantDetail)
			}
			e := rpc.AsError(err)
			if e.Kind() != tt.wantKind || e.Data.Detail != tt.wantDetail {
				t.Errorf("Check() = %v (%s/%s), want %s/%s",
					err, e.Kind(), e.Data.Detail, tt.wantKind, tt.wantDetail)
			}
		})
	}
}

func typed(r Request) Request {
	r.DestTyped = true
	return r
}

// intoPaths is r into another connection, one without buckets.
func intoPaths(r Request) Request {
	r = withDestConn(r, "c2")
	r.DestNoBuckets, r.DestBucket = true, ""
	return r
}

func withDestBucket(r Request, bucket string) Request {
	r.DestBucket = bucket
	return r
}

func noBuckets(r Request) Request {
	r.NoBuckets, r.Bucket, r.DestBucket = true, "", ""
	return r
}

// Another bucket has the same folder names, but they are other folders.
func TestCheckAnotherBucket(t *testing.T) {
	r := request(ModeMove, nil, []string{"dir/sub/"}, "dir/sub/x/")
	r.DestBucket = "b2"
	if _, err := Check(r); err != nil {
		t.Errorf("Check(into dir/sub/x/ of another bucket): %v", err)
	}
	r.DestPrefix = "dir/"
	if _, err := Check(r); err != nil {
		t.Errorf("Check(into dir/ of another bucket): %v", err)
	}
}

// A leading slash in a listed bucket prefix is part of the object key.
func TestMoveToLiteralBucketPrefix(t *testing.T) {
	st := newFakeStorage(map[string][]string{"b": {"dir/x", "archive/x"}})
	m := NewManager(nil)
	defer m.Shutdown()
	res, err := m.Start(t.Context(), st, request(ModeMove, []string{"dir/x"}, nil, "/archive/"))
	if err != nil {
		t.Fatal(err)
	}
	c := wait(t, m, res.Copy.ID)
	if c.Failed != 0 || c.Deleted != 1 || !slices.Equal(st.keys("b"), []string{"/archive/x", "archive/x"}) {
		t.Fatalf("move=%+v, keys=%q", c, st.keys("b"))
	}
}

// refusingSource is a storage whose buckets a move cannot remove sources
// from; it counts the listings.
type refusingSource struct {
	*fakeStorage

	lists int
}

func (r *refusingSource) CheckMoveSource(_ context.Context, bucket string) error {
	return rpc.Problemf("mode", source.ProblemMoveVersioned, "bucket %s has versioning", bucket)
}

func (r *refusingSource) List(ctx context.Context, bucket, prefix string, page func([]Object) error) error {
	r.lists++
	return r.fakeStorage.List(ctx, bucket, prefix, page)
}

// The check of a move's source answers copy.check as Start refuses: before
// anything is listed or copied; a copy does not ask it.
func TestCheckMoveSource(t *testing.T) {
	st := &refusingSource{fakeStorage: newFakeStorage(map[string][]string{"b": {"dir/x"}})}
	move := request(ModeMove, []string{"dir/x"}, nil, "out/")
	if err := CheckMoveSource(t.Context(), st, move); rpc.AsError(err).Data.Detail != source.ProblemMoveVersioned {
		t.Errorf("CheckMoveSource(move) = %v, want %s", err, source.ProblemMoveVersioned)
	}
	if err := CheckMoveSource(t.Context(), st, request(ModeCopy, []string{"dir/x"}, nil, "out/")); err != nil {
		t.Errorf("CheckMoveSource(copy) = %v, want nil", err)
	}
	if err := CheckMoveSource(t.Context(), newFakeStorage(nil), move); err != nil {
		t.Errorf("CheckMoveSource(storage without the check) = %v, want nil", err)
	}

	m := NewManager(nil)
	defer m.Shutdown()
	_, err := m.Start(t.Context(), st, move)
	if rpc.AsError(err).Data.Detail != source.ProblemMoveVersioned {
		t.Errorf("Start(move) = %v, want %s", err, source.ProblemMoveVersioned)
	}
	if st.lists != 0 || len(st.copies) != 0 || !slices.Equal(st.keys("b"), []string{"dir/x"}) {
		t.Errorf("Start(move) listed %d times, copied %q, left %q; want nothing touched",
			st.lists, st.copies, st.keys("b"))
	}
}

type outsideListing struct{ *fakeStorage }

func (o outsideListing) List(ctx context.Context, bucket, prefix string, page func([]Object) error) error {
	return page([]Object{{Key: "untouched"}})
}

func TestMoveRejectsInconsistentListing(t *testing.T) {
	st := outsideListing{newFakeStorage(map[string][]string{"b": {"untouched"}})}
	m := NewManager(nil)
	defer m.Shutdown()
	_, err := m.Start(t.Context(), st, request(ModeMove, nil, []string{"dir/tree/"}, "archive/"))
	if err == nil || rpc.AsError(err).Kind() != rpc.KindProtocol || !slices.Equal(st.keys("b"), []string{"untouched"}) {
		t.Fatalf("move returned %v; keys=%v", err, st.keys("b"))
	}
}
