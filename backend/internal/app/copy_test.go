package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// copyLog records what a copy asked of the fakes, in order.
type copyLog struct {
	calls []string
}

func (l *copyLog) add(call string) { l.calls = append(l.calls, call) }

// fakeCopyObjects is one bucket, or a connection without buckets.
type fakeCopyObjects struct {
	source.Objects

	log       *copyLog
	bucket    string
	deleteErr error
}

func (o fakeCopyObjects) List(_ context.Context, r source.ListRequest) (source.ObjectPage, error) {
	o.log.add("list " + o.bucket + "/" + r.Prefix)
	return source.ObjectPage{Objects: []source.Object{{Key: r.Prefix + "a", Size: 1}}}, nil
}

func (o fakeCopyObjects) Delete(
	_ context.Context, keys, _ []string, _ func(int, int),
) (source.DeleteResult, error) {
	o.log.add("delete " + o.bucket)
	return source.DeleteResult{Deleted: len(keys)}, o.deleteErr
}

func (o fakeCopyObjects) DeleteCopied(_ context.Context, info source.ObjectInfo) error {
	o.log.add("delete copied " + info.Key)
	return o.deleteErr
}

func (fakeCopyObjects) Close() error { return nil }

type copierObjects struct {
	fakeCopyObjects
}

func (o copierObjects) Copy(
	_ context.Context, src source.ObjectRef, dstKey string, co source.CopyOptions,
) (source.Copied, error) {
	o.log.add("objects copy " + src.Key + " " + dstKey)
	return source.Copied{Source: source.ObjectInfo{Key: src.Key, Size: co.PartThreshold}}, nil
}

// movingObjects is the Objects of a connection with paths.
type movingObjects struct {
	copierObjects
}

func (o movingObjects) Move(_ context.Context, from, to string, ifAbsent bool) (int64, error) {
	o.log.add("move " + from + " " + to)
	return 3, nil
}

func (o movingObjects) RemoveEmptyFolders(context.Context, []string) error {
	o.log.add("remove empty folders")
	return nil
}

func (movingObjects) ValidateKey(key string) error {
	if key == "bad" {
		return rpc.InvalidParamsf("bad key")
	}
	return nil
}

// treeObjects lists and deletes the way copies on paths always have.
type treeObjects struct {
	movingObjects
}

func (o treeObjects) ListTree(_ context.Context, prefix string, page func([]source.Object) error) error {
	o.log.add("list tree " + prefix)
	return page([]source.Object{{Key: prefix + "t", Size: 2}})
}

type fakeCopyBuckets struct {
	source.Buckets

	log *copyLog
}

type copierBuckets struct {
	fakeCopyBuckets
}

func (b copierBuckets) Copy(
	_ context.Context, src, dst source.BucketObject, co source.CopyOptions,
) (source.Copied, error) {
	b.log.add("buckets copy " + src.Bucket + " " + dst.Bucket)
	return source.Copied{Source: source.ObjectInfo{Size: co.PartThreshold}}, nil
}

func (copierBuckets) ValidateKey(string) error { return rpc.InvalidParamsf("key too long") }

func (copierBuckets) DeleteBlocked(source.ObjectInfo, time.Time) error {
	return rpc.Errorf(rpc.KindLocked, "locked")
}

func bucketOpener(log *copyLog, objs func(fakeCopyObjects) source.Objects) func(context.Context, string) (source.Objects, error) {
	return func(_ context.Context, bucket string) (source.Objects, error) {
		log.add("open " + bucket)
		return objs(fakeCopyObjects{log: log, bucket: bucket}), nil
	}
}

func plainObjects(o fakeCopyObjects) source.Objects   { return o }
func copyingObjects(o fakeCopyObjects) source.Objects { return copierObjects{fakeCopyObjects: o} }

func TestCopyStorageChoosesTheCopier(t *testing.T) {
	src := source.BucketObject{Bucket: "b1", Ref: source.ObjectRef{Key: "k"}}
	tests := []struct {
		name        string
		giveBuckets func(*copyLog) source.Buckets
		giveObjects func(fakeCopyObjects) source.Objects
		giveDst     string
		wantCalls   []string
		wantErr     string
	}{
		{name: "between buckets on the server, both opened first",
			giveBuckets: func(l *copyLog) source.Buckets { return copierBuckets{fakeCopyBuckets{log: l}} },
			giveObjects: copyingObjects, giveDst: "b2",
			wantCalls: []string{"open b1", "open b2", "buckets copy b1 b2"}},
		{name: "within one bucket of buckets that cannot copy",
			giveBuckets: func(l *copyLog) source.Buckets { return fakeCopyBuckets{log: l} },
			giveObjects: copyingObjects, giveDst: "b1",
			wantCalls: []string{"open b1", "open b1", "open b1", "objects copy k d"}},
		{name: "between buckets that cannot copy",
			giveBuckets: func(l *copyLog) source.Buckets { return fakeCopyBuckets{log: l} },
			giveObjects: copyingObjects, giveDst: "b2",
			wantCalls: []string{"open b1", "open b2"},
			wantErr:   "notImplemented: the storage of the connection cannot copy objects"},
		{name: "objects that cannot copy",
			giveBuckets: func(l *copyLog) source.Buckets { return fakeCopyBuckets{log: l} },
			giveObjects: plainObjects, giveDst: "b1",
			wantCalls: []string{"open b1", "open b1"},
			wantErr:   "notImplemented: the storage of the connection cannot copy objects"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var log copyLog
			b := tt.giveBuckets(&log)
			st := newCopyStorage(&App{copyLimit: 7}, "c", false, b, b, bucketOpener(&log, tt.giveObjects))
			dst := source.BucketObject{Bucket: tt.giveDst, Ref: source.ObjectRef{Key: "d"}}
			copied, err := st.Copy(t.Context(), src, dst, objcopy.CopyOptions{})
			if got := errorOf(err); got != tt.wantErr {
				t.Fatalf("Copy() error = %q, want %q", got, tt.wantErr)
			}
			if err == nil && copied.Source.Size != 7 {
				t.Errorf("Copy() part threshold = %d, want the copy limit 7", copied.Source.Size)
			}
			if diff := cmp.Diff(tt.wantCalls, log.calls); diff != "" {
				t.Errorf("Copy() calls mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// errorOf is kind and message of an error, "" for none.
func errorOf(err error) string {
	if err == nil {
		return ""
	}
	e := rpc.AsError(err)
	return e.Kind() + ": " + e.Message
}

// A connection without buckets moves through its Objects where they can;
// with buckets a move copies and deletes.
func TestCopyStorageMovesWhereTheObjectsCan(t *testing.T) {
	var log copyLog
	paths := movingObjects{copierObjects{fakeCopyObjects{log: &log}}}
	open := func(context.Context, string) (source.Objects, error) { return paths, nil }
	st := newCopyStorage(&App{}, "c", false, nil, paths, open)
	mv, ok := st.(objcopy.Mover)
	if !ok {
		t.Fatalf("newCopyStorage(paths with a Mover) = %T, want an objcopy.Mover", st)
	}
	if size, err := mv.Move(t.Context(), "", "a", "", "b", false); size != 3 || err != nil {
		t.Errorf("Move() = %d, %v, want 3, nil", size, err)
	}
	if err := mv.RemoveEmptyFolders(t.Context(), "", []string{"x/"}); err != nil {
		t.Errorf("RemoveEmptyFolders(): %v", err)
	}
	if diff := cmp.Diff([]string{"move a b", "remove empty folders"}, log.calls); diff != "" {
		t.Errorf("calls mismatch (-want +got):\n%s", diff)
	}

	copying := copierObjects{fakeCopyObjects{log: &log}}
	st = newCopyStorage(&App{}, "c", false, nil, copying, open)
	if _, ok := st.(objcopy.Mover); ok {
		t.Errorf("newCopyStorage(paths without a Mover) = %T, want no objcopy.Mover", st)
	}
	b := copierBuckets{fakeCopyBuckets{log: &log}}
	st = newCopyStorage(&App{}, "c", false, b, b, bucketOpener(&log, copyingObjects))
	if _, ok := st.(objcopy.Mover); ok {
		t.Errorf("newCopyStorage(buckets) = %T, want no objcopy.Mover", st)
	}
}

// Copies on paths list and delete as they always have (fsops.CopyView);
// other storages through their Objects, with the errors of moving data.
func TestCopyStorageListsAndDeletes(t *testing.T) {
	var log copyLog
	tree := treeObjects{movingObjects{copierObjects{fakeCopyObjects{log: &log}}}}
	st := newCopyStorage(&App{}, "c", false, nil, tree,
		func(context.Context, string) (source.Objects, error) { return tree, nil })
	var listed []objcopy.Object
	collect := func(p []objcopy.Object) error {
		listed = append(listed, p...)
		return nil
	}
	if err := st.List(t.Context(), "", "f/", collect); err != nil {
		t.Fatalf("List(paths): %v", err)
	}
	if err := st.DeleteCopied(t.Context(), "", source.ObjectInfo{Key: "f/t"}); err != nil {
		t.Fatalf("Delete(paths): %v", err)
	}

	down := &net.OpError{Op: "dial", Err: errors.New("connection reset")}
	b := copierBuckets{fakeCopyBuckets{log: &log}}
	st = newCopyStorage(&App{}, "c", false, b, b, bucketOpener(&log, func(o fakeCopyObjects) source.Objects {
		o.deleteErr = down
		return o
	}))
	if err := st.List(t.Context(), "b1", "g/", collect); err != nil {
		t.Fatalf("List(buckets): %v", err)
	}
	err := st.DeleteCopied(t.Context(), "b1", source.ObjectInfo{Key: "g/a"})
	if rpc.AsError(err).Kind() != rpc.KindNetwork {
		t.Errorf("DeleteCopied = %v, want network error", err)
	}
	want := []objcopy.Object{{Key: "f/t", Size: 2}, {Key: "g/a", Size: 1}}
	if diff := cmp.Diff(want, listed); diff != "" {
		t.Errorf("listed mismatch (-want +got):\n%s", diff)
	}
	wantCalls := []string{"list tree f/", "delete copied f/t", "open b1", "list b1/g/", "open b1", "delete copied g/a"}
	if diff := cmp.Diff(wantCalls, log.calls); diff != "" {
		t.Errorf("calls mismatch (-want +got):\n%s", diff)
	}
}

// The rules of keys and deletes come from the buckets, or from the objects
// of a connection without buckets; without them there are none.
func TestCopyStorageRules(t *testing.T) {
	var log copyLog
	b := copierBuckets{fakeCopyBuckets{log: &log}}
	paths := movingObjects{copierObjects{fakeCopyObjects{log: &log}}}
	plain := fakeCopyObjects{log: &log}
	open := bucketOpener(&log, plainObjects)
	tests := []struct {
		name          string
		giveStorage   objcopy.Storage
		giveKey       string
		wantKeyErr    string
		wantDeleteErr string
	}{
		{"buckets", newCopyStorage(&App{}, "c", false, b, b, open), "k",
			"invalidParams: key too long", "locked: locked"},
		{"paths, a good key", newCopyStorage(&App{}, "c", false, nil, paths, open), "k", "", ""},
		{"paths, a bad key", newCopyStorage(&App{}, "c", false, nil, paths, open), "bad",
			"invalidParams: bad key", ""},
		{"no rules", newCopyStorage(&App{}, "c", false, nil, plain, open), "bad", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, vok := tt.giveStorage.(source.KeyValidator)
			g, gok := tt.giveStorage.(source.DeleteGuard)
			if !vok || !gok {
				t.Fatalf("%T is a KeyValidator %v and a DeleteGuard %v, want both", tt.giveStorage, vok, gok)
			}
			if got := errorOf(v.ValidateKey(tt.giveKey)); got != tt.wantKeyErr {
				t.Errorf("ValidateKey(%q) = %q, want %q", tt.giveKey, got, tt.wantKeyErr)
			}
			if got := errorOf(g.DeleteBlocked(source.ObjectInfo{}, time.Now())); got != tt.wantDeleteErr {
				t.Errorf("DeleteBlocked() = %q, want %q", got, tt.wantDeleteErr)
			}
		})
	}
	if len(log.calls) != 0 {
		t.Errorf("the rules asked the storage %v, want nothing", log.calls)
	}
}

// A move where the provider's matrix has none is refused by copy.check and
// copy.start alike, without a request to the storage (the endpoint is closed);
// a storage without buckets is not opened to check a move.
func TestCheckCopyRefusesUnsupportedMoves(t *testing.T) {
	a := newConnApp(t)
	secret := "secret"
	s3c, err := a.conns.Create(t.Context(), conn.Input{Name: "s3", Provider: minio.ID,
		Settings: json.RawMessage(`{"endpoint":"http://127.0.0.1:1","accessKeyId":"AK"}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(s3): %v", err)
	}
	dir, err := a.conns.Create(t.Context(), conn.Input{Name: "dir", Provider: testdir.PathsID,
		Settings: json.RawMessage(`{"root":"/nonexistent"}`)})
	if err != nil {
		t.Fatalf("Create(testpaths): %v", err)
	}
	params := func(connID, bucket string, mode objcopy.Mode) copyParams {
		return copyParams{bucketRef: bucketRef{ConnID: connID, Bucket: bucket}, Prefix: "a/",
			Keys: []string{"a/x"}, DestBucket: bucket, DestPrefix: "b/", Mode: mode}
	}
	tests := []struct {
		name string
		give copyParams
		want check
	}{
		{"s3 move", params(s3c.ID, "bk", objcopy.ModeMove),
			check{Field: "mode", Reason: source.ProblemMoveUnsupported}},
		{"paths move", params(dir.ID, "", objcopy.ModeMove), check{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := a.checkCopy(t.Context(), tt.give)
			if err != nil {
				t.Fatalf("checkCopy() error = %v", err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("checkCopy() mismatch (-want +got):\n%s", diff)
			}
		})
	}
	_, err = a.startCopy(t.Context(), copyStartParams{copyParams: params(s3c.ID, "bk", objcopy.ModeMove)})
	if e := rpc.AsError(err); e.Kind() != rpc.KindValidation || e.Data.Detail != source.ProblemMoveUnsupported {
		t.Errorf("startCopy(move) = %v, want validation %s", err, source.ProblemMoveUnsupported)
	}
}
