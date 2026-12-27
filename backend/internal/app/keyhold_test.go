package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

// deleteDuring tries key.delete of keyID at the moment a write happens and
// remembers the answer. The write took the key as the default of bucket
// connID/bucket; that default is cleared first, so that only the hold of the
// write can refuse the delete.
type deleteDuring struct {
	t      *testing.T
	a      *App
	keyID  string
	connID string
	bucket string
	err    error
	tried  bool
}

func (d *deleteDuring) try() {
	d.tried = true
	if err := d.a.keys.ClearDefault(d.connID, d.bucket); err != nil {
		d.t.Errorf("ClearDefault(): %v", err)
	}
	_, d.err = d.a.deleteKey(d.t.Context(), keyDeleteParams{ID: d.keyID})
}

// wantRefusedThenFree checks that the delete during the write was refused as
// in use, and that the operation let the key go when it ended.
func (d *deleteDuring) wantRefusedThenFree(op string) {
	d.t.Helper()
	if !d.tried {
		d.t.Fatalf("%s never wrote", op)
	}
	if e := rpc.AsError(d.err); e.Kind() != rpc.KindConflict || e.Data.Detail != keys.ProblemKeyInUse {
		d.t.Errorf("key.delete during %s = %v, want conflict %s", op, d.err, keys.ProblemKeyInUse)
	}
	if !d.a.keys.Has(d.keyID) {
		d.t.Fatalf("key.delete during %s removed the key", op)
	}
	if err := d.a.keys.CheckUnheld(d.keyID); err != nil {
		d.t.Errorf("after %s ended: %v, want the key free", op, err)
	}
}

// heldObjects is a bucket whose writes run d.try (any other call panics on
// the nil interface).
type heldObjects struct {
	storage.Versioned

	d   *deleteDuring
	err error
}

func (o heldObjects) CreateFolder(_ context.Context, prefix string, _ source.WriteOptions) (string, source.Written, error) {
	o.d.try()
	return prefix, source.Written{}, o.err
}

func (o heldObjects) PromoteVersion(context.Context, source.ObjectRef, source.CopyOptions) (source.Written, error) {
	o.d.try()
	return source.Written{VersionID: "v2"}, o.err
}

func (heldObjects) Close() error { return nil }

// newHeldApp is an App with an S3 connection whose bucket "b" has a default key.
func newHeldApp(t *testing.T) (*App, string, keys.Key) {
	t.Helper()
	a, _ := newKeyApp(t)
	secret := "secret"
	c, err := a.conns.Create(t.Context(), conn.Input{Name: "s3", Provider: minio.ID,
		Settings: json.RawMessage(`{"endpoint":"https://127.0.0.1:1","accessKeyId":"AK"}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	k := importTestKey(t, a, "Main", "a1")
	if err := a.keys.SetDefault(keys.Default{ConnID: c.ID, Bucket: "b", KeyID: k.ID}); err != nil {
		t.Fatalf("SetDefault(): %v", err)
	}
	return a, c.ID, k
}

// key.delete waits for a folder creation or a promotion that writes with the
// key, whether the write succeeds or fails, and is free once it has ended.
func TestWritesHoldTheirKey(t *testing.T) {
	tests := []struct {
		name    string
		giveErr error
		write   func(a *App, objs heldObjects, b bucketRef) error
	}{
		{"create folder", nil, func(a *App, objs heldObjects, b bucketRef) error {
			_, err := a.createFolder(context.Background(), objs, folderParams{bucketRef: b, Name: "new"})
			return err
		}},
		{"create folder fails", errors.New("refused"), func(a *App, objs heldObjects, b bucketRef) error {
			_, err := a.createFolder(context.Background(), objs, folderParams{bucketRef: b, Name: "new"})
			return err
		}},
		{"promote", nil, func(a *App, objs heldObjects, b bucketRef) error {
			ref := objectRef{bucketRef: b, Key: "k", VersionID: "v1"}
			_, err := a.promoteVersion(context.Background(), objs, promoteParams{
				versionParams: versionParams{objectRef: ref}, KeyID: objs.d.keyID})
			return err
		}},
		{"promote fails", errors.New("refused"), func(a *App, objs heldObjects, b bucketRef) error {
			ref := objectRef{bucketRef: b, Key: "k", VersionID: "v1"}
			_, err := a.promoteVersion(context.Background(), objs, promoteParams{
				versionParams: versionParams{objectRef: ref}, KeyID: objs.d.keyID})
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, connID, k := newHeldApp(t)
			d := &deleteDuring{t: t, a: a, keyID: k.ID, connID: connID, bucket: "b"}
			objs := heldObjects{d: d, err: tt.giveErr}
			err := tt.write(a, objs, bucketRef{ConnID: connID, Bucket: "b"})
			if !errors.Is(err, tt.giveErr) {
				t.Fatalf("write = %v, want %v", err, tt.giveErr)
			}
			d.wantRefusedThenFree(tt.name)
		})
	}
}

// A copy holds the key it writes with until the copy is recorded: the key
// of the destination bucket, or, without one, the key it read the source
// with.
func TestCopyHoldsItsKeys(t *testing.T) {
	tests := []struct {
		name       string
		giveDst    string
		giveErr    error
		wantRecord bool
	}{
		{"destination key", "b", nil, true},
		{"read key written again", "plain", nil, true},
		{"failed", "b", rpc.Errorf(rpc.KindAccessDenied, "denied"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, connID, k := newHeldApp(t)
			if err := a.keys.SetDefault(keys.Default{ConnID: connID, Bucket: "src", KeyID: k.ID}); err != nil {
				t.Fatalf("SetDefault(src): %v", err)
			}
			d := &deleteDuring{t: t, a: a, keyID: k.ID, connID: connID, bucket: "src"}
			s := objectsCopy{a: a, connID: connID, customerKeys: true}
			src := source.BucketObject{Bucket: "src", Ref: source.ObjectRef{Key: "a"}}
			dst := source.BucketObject{Bucket: tt.giveDst, Ref: source.ObjectRef{Key: "a"}}
			var wrote *source.CustomerKey
			_, err := s.copyWithKeys(t.Context(), src, dst,
				func(_ context.Context, o source.CopyOptions) (source.Copied, error) {
					wrote = o.Write.CustomerKey
					if err := a.keys.ClearDefault(connID, "b"); err != nil {
						t.Errorf("ClearDefault(b): %v", err)
					}
					d.try()
					return source.Copied{ETag: "e"}, tt.giveErr
				})
			if !errors.Is(err, tt.giveErr) {
				t.Fatalf("copyWithKeys() = %v, want %v", err, tt.giveErr)
			}
			if wrote == nil {
				t.Fatalf("the copy wrote without a key")
			}
			d.wantRefusedThenFree(tt.name)
			if got := knownObjects(t, a, k.ID); (got == 1) != tt.wantRecord {
				t.Errorf("knownObjects after the copy = %d, want a record: %v", got, tt.wantRecord)
			}
		})
	}
}
