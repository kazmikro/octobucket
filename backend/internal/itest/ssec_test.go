//go:build integration

package itest

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"os"
	pathpkg "path"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/transfer"
)

// No RPC method carries a customer key yet, so SSE-C is tested on the layers
// below: s3x and the transfer manager, against the TLS endpoint (servers
// refuse SSE-C over plain HTTP).
type ssecEnv struct {
	connID    string
	client    *s3.Client
	clients   *s3x.Clients
	transfers *transfer.Manager
}

func newSSECEnv(t *testing.T) ssecEnv {
	t.Helper()
	e := LoadEnv(t)
	cm, err := conn.Open(t.TempDir(), creds.NewMemory(), builtin.Registry())
	if err != nil {
		t.Fatalf("conn.Open: %v", err)
	}
	settings, err := json.Marshal(s3kind.Settings{
		Endpoint: e.TLSEndpoint, Region: e.Region, AccessKeyID: e.Root.Key, PathStyle: true,
		CACert: e.CAPEM(t),
	})
	if err != nil {
		t.Fatalf("json.Marshal(settings): %v", err)
	}
	c, err := cm.Create(Ctx(t), conn.Input{
		Name: "tls", Provider: StandProvider, Settings: settings,
		Secrets: map[string]*string{s3kind.SecretAccessKey: &e.Root.Secret},
	})
	if err != nil {
		t.Fatalf("conn.Manager.Create: %v", err)
	}
	clients := s3x.NewClients(cm, builtin.Registry())
	client, _, err := clients.For(Ctx(t), c.ID)
	if err != nil {
		t.Fatalf("Clients.For(%s): %v", c.ID, err)
	}
	tm := transfer.NewManager(nil)
	t.Cleanup(tm.Shutdown)
	return ssecEnv{connID: c.ID, client: client, clients: clients, transfers: tm}
}

// open opens a bucket the way the backend does for a transfer.
func (e ssecEnv) open(bucket string) func(ctx context.Context) (source.Objects, error) {
	return func(ctx context.Context) (source.Objects, error) {
		b, err := s3x.NewRuntime(e.clients).Buckets(ctx, e.connID)
		if err != nil {
			return nil, err
		}
		return b.Objects(ctx, bucket)
	}
}

func (e ssecEnv) wait(t *testing.T, id string) transfer.View {
	t.Helper()
	var done transfer.View
	finished := waitFor(t, time.Minute, func() bool {
		for _, v := range e.transfers.List() {
			if v.ID != id {
				continue
			}
			switch v.State {
			case transfer.StateDone, transfer.StateFailed, transfer.StateCanceled:
				done = v
				return true
			}
		}
		return false
	})
	if !finished {
		t.Fatalf("transfer %s did not finish within %v", id, time.Minute)
	}
	return done
}

func (e ssecEnv) upload(t *testing.T, bucket, key string, data []byte, a s3x.Access) {
	t.Helper()
	prefix, name := pathpkg.Split(key)
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
	res, err := e.transfers.Upload(Ctx(t), transfer.UploadRequest{
		ConnID: e.connID, Bucket: bucket, Prefix: prefix, LocalPath: path, Open: e.open(bucket),
		Addressing: source.AddressingBuckets, Write: source.WriteOptions{CustomerKey: a.Key},
		OnConflict: string(conflict.Replace),
	})
	if err != nil {
		t.Fatalf("Manager.Upload(%s): %v", key, err)
	}
	if v := e.wait(t, res.Items[0].ID); v.State != transfer.StateDone {
		t.Fatalf("Manager.Upload(%s) = %s (%v), want %s", key, v.State, v.Error, transfer.StateDone)
	}
}

func (e ssecEnv) download(
	t *testing.T, ref s3x.ObjectRef, a s3x.Access,
) ([]byte, error) {
	t.Helper()
	v, err := e.transfers.Download(Ctx(t), transfer.DownloadRequest{
		ConnID: e.connID, Bucket: ref.Bucket, Key: ref.Key, VersionID: ref.VersionID,
		Folder: t.TempDir(), Open: e.open(ref.Bucket), Read: source.ReadOptions{CustomerKey: a.Key},
	})
	if err != nil {
		return nil, err
	}
	if v = e.wait(t, v.ID); v.State != transfer.StateDone {
		t.Fatalf("Manager.Download(%s) = %s (%v), want %s",
			ref.Key, v.State, v.Error, transfer.StateDone)
	}
	data, err := os.ReadFile(v.LocalPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", v.LocalPath, err)
	}
	return data, nil
}

func customerKey(t *testing.T) s3x.Access {
	t.Helper()
	k, err := s3x.NewCustomerKey(randomBytes(s3x.CustomerKeySize))
	if err != nil {
		t.Fatalf("s3x.NewCustomerKey: %v", err)
	}
	return s3x.Access{Key: &k}
}

func TestSSEC_ReadNeedsTheKeyOfTheObject(t *testing.T) {
	e := newSSECEnv(t)
	bucket := NewBucket(t, e.client, BucketOptions{})
	key, other := customerKey(t), customerKey(t)
	// Larger than s3x.PartSize: a multipart upload and a ranged download.
	data := randomBytes(s3x.PartSize + 1<<20)
	e.upload(t, bucket, "big.bin", data, key)
	e.upload(t, bucket, "plain.txt", []byte("plain"), s3x.Access{})
	enc := s3x.ObjectRef{Bucket: bucket, Key: "big.bin"}
	plain := s3x.ObjectRef{Bucket: bucket, Key: "plain.txt"}

	tests := []struct {
		name     string
		giveRef  s3x.ObjectRef
		giveKey  s3x.Access
		wantKind string
		wantMode string
	}{
		{name: "the right key", giveRef: enc, giveKey: key, wantMode: s3x.EncryptionCustomerKey},
		{name: "no key", giveRef: enc, wantKind: rpc.KindKeyRequired},
		{name: "another key", giveRef: enc, giveKey: other, wantKind: rpc.KindKeyMismatch},
		{name: "plain object", giveRef: plain, wantMode: s3x.EncryptionNotDetected},
		{name: "a key for a plain object", giveRef: plain, giveKey: key, wantKind: rpc.KindKeyMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := s3x.Head(Ctx(t), e.client, tt.giveRef, tt.giveKey)
			expectKind(t, "s3x.Head("+tt.giveRef.Key+")", err, tt.wantKind)
			if info.Encryption.Mode != tt.wantMode {
				t.Errorf("s3x.Head(%s) encryption mode = %q, want %q",
					tt.giveRef.Key, info.Encryption.Mode, tt.wantMode)
			}
			_, err = e.download(t, tt.giveRef, tt.giveKey)
			expectKind(t, "Manager.Download("+tt.giveRef.Key+")", err, tt.wantKind)
		})
	}

	got, err := e.download(t, enc, key)
	if err != nil {
		t.Fatalf("Manager.Download(big.bin): %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Error("Manager.Download(big.bin) returned other content than was uploaded")
	}
	exists, err := s3x.Exists(Ctx(t), e.client, bucket, "big.bin")
	if err != nil {
		t.Fatalf("s3x.Exists(big.bin) without the key: %v", err)
	}
	if !exists {
		t.Error("s3x.Exists(big.bin) without the key = false, want true")
	}
}

func TestSSEC_PromoteVersionKeepsTheCustomerKey(t *testing.T) {
	const partSize = 5 << 20 // the smallest part a multipart copy may have
	tests := []struct {
		name          string
		giveSize      int
		giveCopyLimit int64
	}{
		{name: "single copy", giveSize: 1 << 10},
		{name: "multipart copy", giveSize: partSize + 1<<20, giveCopyLimit: partSize},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newSSECEnv(t)
			bucket := NewBucket(t, e.client, BucketOptions{Versioning: true})
			key := customerKey(t)
			old := randomBytes(tt.giveSize)
			e.upload(t, bucket, "doc", old, key)
			ref := s3x.ObjectRef{Bucket: bucket, Key: "doc"}
			first, err := s3x.Head(Ctx(t), e.client, ref, key)
			if err != nil {
				t.Fatalf("s3x.Head(doc): %v", err)
			}
			e.upload(t, bucket, "doc", []byte("newer"), key)
			ref.VersionID = first.VersionID

			_, err = s3x.PromoteVersion(Ctx(t), e.client, ref, s3x.Access{}, s3x.Access{}, tt.giveCopyLimit)
			expectKind(t, "s3x.PromoteVersion(without a key)", err, rpc.KindKeyRequired)

			promoted, err := s3x.PromoteVersion(Ctx(t), e.client, ref, key, key, tt.giveCopyLimit)
			if err != nil {
				t.Fatalf("s3x.PromoteVersion(with the key): %v", err)
			}
			if promoted.VersionID == "" || promoted.VersionID == first.VersionID {
				t.Fatalf("s3x.PromoteVersion() = %q, want a new version", promoted.VersionID)
			}
			current := s3x.ObjectRef{Bucket: bucket, Key: "doc"}
			_, err = s3x.Head(Ctx(t), e.client, current, s3x.Access{})
			expectKind(t, "s3x.Head(doc) without a key", err, rpc.KindKeyRequired) // not downgraded to plain storage
			got, err := e.download(t, current, key)
			if err != nil {
				t.Fatalf("Manager.Download(doc): %v", err)
			}
			if !bytes.Equal(got, old) {
				t.Error("Manager.Download(doc) returned other content than the promoted version")
			}

			// Read with one key, written with another: the copy is re-encrypted.
			other := customerKey(t)
			_, err = s3x.PromoteVersion(Ctx(t), e.client, ref, key, other, tt.giveCopyLimit)
			if err != nil {
				t.Fatalf("s3x.PromoteVersion(another write key): %v", err)
			}
			_, err = s3x.Head(Ctx(t), e.client, current, key)
			expectKind(t, "s3x.Head(doc) with the old key", err, rpc.KindKeyMismatch)
			got, err = e.download(t, current, other)
			if err != nil {
				t.Fatalf("Manager.Download(doc) with the new key: %v", err)
			}
			if !bytes.Equal(got, old) {
				t.Error("Manager.Download(doc) after re-keying returned other content than promoted")
			}
		})
	}
}

func TestSSEC_ObjectHeadOverRPC(t *testing.T) {
	e := newSSECEnv(t)
	bucket := NewBucket(t, e.client, BucketOptions{})
	e.upload(t, bucket, "secret.bin", []byte("secret"), customerKey(t))
	e.upload(t, bucket, "plain.txt", []byte("plain"), s3x.Access{})

	env := LoadEnv(t)
	b := StartBackend(t)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", env.TLSConnInput(t, "tls", env.Root), &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	head := func(key string) (objectHead, error) {
		var h objectHead
		err := b.Call(Ctx(t), "object.head",
			map[string]any{"connectionId": c.ID, "bucket": bucket, "key": key}, &h)
		return h, err
	}

	h, err := head("plain.txt")
	if err != nil {
		t.Errorf("object.head(plain.txt): %v", err)
	} else if h.Encryption.Mode != s3x.EncryptionNotDetected {
		t.Errorf("object.head(plain.txt) encryption mode = %q, want %q",
			h.Encryption.Mode, s3x.EncryptionNotDetected)
	}
	_, err = head("secret.bin")
	expectKind(t, "object.head(secret.bin)", err, rpc.KindKeyRequired)
}

// A locked SSE-C version is recognised as locked although a HEAD without
// its key is refused: the client offers the bypass for GOVERNANCE.
func TestSSEC_LockedVersionNamesItsLock(t *testing.T) {
	e := newSSECEnv(t)
	bucket := NewBucket(t, e.client, BucketOptions{ObjectLock: true})
	raw := customerKey(t).Key.Bytes()
	sum := md5.Sum(raw)
	out, err := e.client.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("locked.bin"),
		Body:                      bytes.NewReader([]byte("secret")),
		SSECustomerAlgorithm:      aws.String("AES256"),
		SSECustomerKey:            aws.String(base64.StdEncoding.EncodeToString(raw)),
		SSECustomerKeyMD5:         aws.String(base64.StdEncoding.EncodeToString(sum[:])),
		ObjectLockMode:            types.ObjectLockModeGovernance,
		ObjectLockRetainUntilDate: aws.Time(time.Now().Add(time.Hour)),
	})
	if err != nil {
		t.Fatalf("PutObject(locked.bin): %v", err)
	}

	env := LoadEnv(t)
	b := StartBackend(t)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", env.TLSConnInput(t, "tls", env.Root), &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	ref := map[string]any{
		"connectionId": c.ID, "bucket": bucket, "key": "locked.bin", "versionId": aws.ToString(out.VersionId),
	}
	expectKind(t, "object.head(locked.bin)", b.Call(Ctx(t), "object.head", ref, nil), rpc.KindKeyRequired)
	expectDetail(t, "object.deleteVersion(locked.bin)", b.Call(Ctx(t), "object.deleteVersion", ref, nil),
		rpc.KindLocked, s3x.LockedGovernance)
	if err := b.Call(Ctx(t), "object.deleteVersionBypass", ref, nil); err != nil {
		t.Fatalf("object.deleteVersionBypass(locked.bin): %v", err)
	}
}
