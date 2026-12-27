package app

import (
	"context"
	"encoding/json"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

func writesRefused() error {
	return &source.WritesRefusedError{Err: rpc.Errorf(rpc.KindConflict, "emptied").WithDetail("emptying")}
}

// refusingBucket refuses writes; any other call panics on the nil
// interface, so nothing is written past the refusal.
type refusingBucket struct {
	storage.Versioned
}

func (refusingBucket) CheckWrites(context.Context) error { return writesRefused() }

func (refusingBucket) Close() error { return nil }

func refusal(err error) string {
	if err == nil {
		return ""
	}
	return rpc.AsError(err).Data.Detail
}

// Every write of the browser into a bucket asks it first.
func TestBrowserWritesAskTheBucket(t *testing.T) {
	a := newConnApp(t)
	secret := "secret"
	c, err := a.conns.Create(t.Context(), conn.Input{Name: "s3", Provider: minio.ID,
		Settings: json.RawMessage(`{"endpoint":"http://127.0.0.1:1","accessKeyId":"AK"}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	b := bucketRef{ConnID: c.ID, Bucket: "b"}
	objs := refusingBucket{}

	_, err = a.createFolder(t.Context(), objs, folderParams{bucketRef: b, Name: "new"})
	if refusal(err) != "emptying" {
		t.Errorf("createFolder() = %v, want the refusal", err)
	}
	ref := objectRef{bucketRef: b, Key: "k", VersionID: "v1"}
	_, err = a.promoteVersion(t.Context(), objs, promoteParams{versionParams: versionParams{objectRef: ref}})
	if refusal(err) != "emptying" {
		t.Errorf("promoteVersion() = %v, want the refusal", err)
	}
	_, err = a.restoreObjects(t.Context(), objs, restoreParams{bucketRef: b, Keys: []string{"k"}})
	if refusal(err) != "emptying" {
		t.Errorf("restoreObjects() = %v, want the refusal", err)
	}
}

// A copy asks the bucket it writes into; a sync job its destination bucket.
func TestCopyAndJobStoreAskTheBucket(t *testing.T) {
	var log copyLog
	open := func(_ context.Context, bucket string) (source.Objects, error) {
		log.add("open " + bucket)
		if bucket == "emptied" {
			return refusingBucket{}, nil
		}
		return fakeCopyObjects{log: &log, bucket: bucket}, nil
	}
	b := fakeCopyBuckets{log: &log}
	st := newCopyStorage(&App{}, "c", false, b, b, open)
	wc, ok := st.(objcopy.WriteChecker)
	if !ok {
		t.Fatalf("copy storage %T is no objcopy.WriteChecker", st)
	}
	if err := wc.CheckWrites(t.Context(), "emptied"); refusal(err) != "emptying" {
		t.Errorf("CheckWrites(emptied) = %v, want the refusal", err)
	}
	if err := wc.CheckWrites(t.Context(), "plain"); err != nil {
		t.Errorf("CheckWrites(plain) = %v, want nil", err)
	}

	js := jobStore{objects: func(ctx context.Context, _, bucket string) (source.Objects, error) {
		return open(ctx, bucket)
	}}
	if err := js.CheckWrites(t.Context(), "c", "emptied"); refusal(err) != "emptying" {
		t.Errorf("jobStore.CheckWrites(emptied) = %v, want the refusal", err)
	}
	if err := js.CheckWrites(t.Context(), "c", "plain"); err != nil {
		t.Errorf("jobStore.CheckWrites(plain) = %v, want nil", err)
	}
}
