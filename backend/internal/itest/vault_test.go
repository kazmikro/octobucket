//go:build integration

package itest

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3x"
)

// vaultEnv is a backend with a TLS connection, a bucket and one imported key.
type vaultEnv struct {
	// ssec reaches the same stand without the backend, through a connection
	// of its own (not connID): to write objects with a key directly and to
	// look at what the backend wrote.
	ssec   ssecEnv
	b      *Backend
	connID string
	bucket string
	keyID  string
	raw    []byte
}

func newVaultEnv(t *testing.T, o BucketOptions, backendEnv ...string) vaultEnv {
	t.Helper()
	e := newSSECEnv(t)
	env := LoadEnv(t)
	b := StartBackend(t, backendEnv...)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", env.TLSConnInput(t, "tls", env.Root), &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	v := vaultEnv{
		ssec: e, b: b, connID: c.ID,
		bucket: NewBucket(t, e.client, o), raw: randomBytes(s3x.CustomerKeySize),
	}
	v.keyID = v.b.importKey(t, "main", v.raw)
	return v
}

func (v vaultEnv) access(t *testing.T) s3x.Access {
	t.Helper()
	k, err := s3x.NewCustomerKey(v.raw)
	if err != nil {
		t.Fatalf("s3x.NewCustomerKey(main): %v", err)
	}
	return s3x.Access{Key: &k}
}

func (v vaultEnv) setDefault(t *testing.T, bucket, keyID string) {
	t.Helper()
	err := v.b.Call(Ctx(t), "key.setDefault", map[string]any{
		"connectionId": v.connID, "bucket": bucket, "keyId": keyID,
	}, nil)
	if err != nil {
		t.Fatalf("key.setDefault(bucket %q): %v", bucket, err)
	}
}

func (v vaultEnv) head(t *testing.T, key, keyID string) (objectHead, error) {
	t.Helper()
	p := map[string]any{"connectionId": v.connID, "bucket": v.bucket, "key": key}
	if keyID != "" {
		p["keyId"] = keyID
	}
	var h objectHead
	err := v.b.Call(Ctx(t), "object.head", p, &h)
	return h, err
}

func (v vaultEnv) uploadRPC(t *testing.T, key, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src")
	writeFile(t, path, content)
	var res struct {
		Items []Transfer `json:"items"`
	}
	p := uploadAs(t, key, path)
	p["connectionId"], p["bucket"], p["onConflict"] = v.connID, v.bucket, "replace"
	err := v.b.Call(Ctx(t), "transfer.upload", p, &res)
	if err != nil {
		t.Fatalf("transfer.upload(%s): %v", key, err)
	}
	if tr := v.b.WaitTransfer(t, res.Items[0].ID, 30*time.Second); tr.State != "done" {
		t.Fatalf("transfer.upload(%s) = %+v, want done", key, tr)
	}
}

func (v vaultEnv) downloadRPC(t *testing.T, key string) (string, error) {
	t.Helper()
	return v.downloadFrom(t, v.bucket, key)
}

func (v vaultEnv) downloadFrom(t *testing.T, bucket, key string) (string, error) {
	t.Helper()
	var tr Transfer
	err := v.b.Call(Ctx(t), "transfer.download", map[string]any{
		"connectionId": v.connID, "bucket": bucket, "key": key, "folder": t.TempDir(),
	}, &tr)
	if err != nil {
		return "", err
	}
	if tr = v.b.WaitTransfer(t, tr.ID, 30*time.Second); tr.State != "done" {
		t.Fatalf("transfer.download(%s/%s) = %+v, want done", bucket, key, tr)
	}
	data, err := os.ReadFile(tr.LocalPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", tr.LocalPath, err)
	}
	return string(data), nil
}

// Make Current of a version under an old key, in a bucket that now has
// another: the new current version gets the bucket's key.
func TestVault_PromoteVersionWritesWithTheBucketKey(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{Versioning: true})
	oldRaw := randomBytes(s3x.CustomerKeySize)
	oldID := v.b.importKey(t, "old", oldRaw)
	oldKey, err := s3x.NewCustomerKey(oldRaw)
	if err != nil {
		t.Fatalf("s3x.NewCustomerKey(old): %v", err)
	}
	v.ssec.upload(t, v.bucket, "doc.txt", []byte("first"), s3x.Access{Key: &oldKey})
	ref := s3x.ObjectRef{Bucket: v.bucket, Key: "doc.txt"}
	first, err := s3x.Head(Ctx(t), v.ssec.client, ref, s3x.Access{Key: &oldKey})
	if err != nil {
		t.Fatalf("s3x.Head(doc.txt): %v", err)
	}
	v.setDefault(t, v.bucket, v.keyID)
	v.uploadRPC(t, "doc.txt", "second")

	promote := map[string]any{
		"connectionId": v.connID, "bucket": v.bucket, "key": "doc.txt", "versionId": first.VersionID,
	}
	// The bucket's key is not the one of the old version.
	expectKind(t, "object.promoteVersion", v.b.Call(Ctx(t), "object.promoteVersion", promote, nil), rpc.KindKeyMismatch)
	promote["keyId"] = oldID
	if err := v.b.Call(Ctx(t), "object.promoteVersion", promote, nil); err != nil {
		t.Fatalf("object.promoteVersion(keyId old): %v", err)
	}

	got, err := v.downloadRPC(t, "doc.txt")
	if err != nil {
		t.Fatalf("transfer.download(doc.txt) with the bucket's key: %v", err)
	}
	if got != "first" {
		t.Errorf("transfer.download(doc.txt) = %q, want %q", got, "first")
	}
	_, err = s3x.Head(Ctx(t), v.ssec.client, ref, s3x.Access{Key: &oldKey})
	expectKind(t, "s3x.Head(doc.txt) with the old key", err, rpc.KindKeyMismatch) // no longer under the old key
}

func TestVault_DefaultKeysEncryptAndDecrypt(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{})
	v.ssec.upload(t, v.bucket, "old-plain.txt", []byte("plain"), s3x.Access{})
	v.setDefault(t, v.bucket, v.keyID)

	v.uploadRPC(t, "doc.txt", "secret")
	err := v.b.Call(Ctx(t), "object.createFolder",
		map[string]any{"connectionId": v.connID, "bucket": v.bucket, "prefix": "", "name": "dir"}, nil)
	if err != nil {
		t.Fatalf("object.createFolder: %v", err)
	}
	// Seen without the vault, both new objects need the key.
	for _, key := range []string{"doc.txt", "dir/"} {
		_, err := s3x.Head(Ctx(t), v.ssec.client, s3x.ObjectRef{Bucket: v.bucket, Key: key}, s3x.Access{})
		expectKind(t, "s3x.Head("+key+") without a key", err, rpc.KindKeyRequired)
	}

	h, err := v.head(t, "doc.txt", "")
	if err != nil {
		t.Errorf("object.head(doc.txt): %v", err)
	} else if h.Encryption.Mode != s3x.EncryptionCustomerKey || h.Encryption.KeyID != v.keyID {
		t.Errorf("object.head(doc.txt) encryption = %+v, want %s with key %s",
			h.Encryption, s3x.EncryptionCustomerKey, v.keyID)
	}
	h, err = v.head(t, "old-plain.txt", "")
	if err != nil {
		t.Errorf("object.head(old-plain.txt): %v", err)
	} else if h.Encryption.Mode != s3x.EncryptionNotDetected || h.Encryption.KeyID != "" {
		t.Errorf("object.head(old-plain.txt) encryption = %+v, want %s without a key",
			h.Encryption, s3x.EncryptionNotDetected)
	}
	for key, want := range map[string]string{"doc.txt": "secret", "old-plain.txt": "plain"} {
		if got, err := v.downloadRPC(t, key); err != nil {
			t.Errorf("transfer.download(%s): %v", key, err)
		} else if got != want {
			t.Errorf("transfer.download(%s) = %q, want %q", key, got, want)
		}
	}

	cfg, err := os.ReadFile(filepath.Join(v.b.ConfigDir, "keys.json"))
	if err != nil {
		t.Fatalf("ReadFile(keys.json): %v", err)
	}
	if bytes.Contains(cfg, []byte(base64.StdEncoding.EncodeToString(v.raw))) {
		t.Error("keys.json contains the key material")
	}
	v.b.AssertNoSecretsLogged(t, base64.StdEncoding.EncodeToString(v.raw))
}

func TestVault_ExplicitKeyAndMissingDefault(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{})
	v.ssec.upload(t, v.bucket, "doc.txt", []byte("secret"), v.access(t))
	otherID := v.b.importKey(t, "other", randomBytes(s3x.CustomerKeySize))

	_, err := v.head(t, "doc.txt", "")
	expectKind(t, "object.head(doc.txt)", err, rpc.KindKeyRequired) // no default: nothing is guessed
	_, err = v.downloadRPC(t, "doc.txt")
	expectKind(t, "transfer.download(doc.txt)", err, rpc.KindKeyRequired)

	h, err := v.head(t, "doc.txt", v.keyID)
	if err != nil {
		t.Errorf("object.head(doc.txt, keyId main): %v", err)
	} else if h.Encryption.KeyID != v.keyID {
		t.Errorf("object.head(doc.txt, keyId main) encryption = %+v, want key %s",
			h.Encryption, v.keyID)
	}
	_, err = v.head(t, "doc.txt", otherID)
	expectKind(t, "object.head(doc.txt, keyId other)", err, rpc.KindKeyMismatch)

	// A wrong default is not replaced by a guess either.
	v.setDefault(t, v.bucket, otherID)
	_, err = v.head(t, "doc.txt", "")
	expectKind(t, "object.head(doc.txt) with a wrong default", err, rpc.KindKeyMismatch)

	expectKind(t, "key.delete(default key)",
		v.b.Call(Ctx(t), "key.delete", map[string]any{"id": otherID}, nil), rpc.KindConflict)
	err = v.b.Call(Ctx(t), "key.clearDefault",
		map[string]any{"connectionId": v.connID, "bucket": v.bucket}, nil)
	if err != nil {
		t.Fatalf("key.clearDefault: %v", err)
	}
	if err := v.b.Call(Ctx(t), "key.delete", map[string]any{"id": otherID}, nil); err != nil {
		t.Fatalf("key.delete after key.clearDefault: %v", err)
	}
}

func TestVault_PromoteVersionUsesTheDefaultKey(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{Versioning: true})
	v.setDefault(t, "", v.keyID) // connection default
	v.uploadRPC(t, "doc.txt", "first")
	first, err := v.head(t, "doc.txt", "")
	if err != nil {
		t.Fatalf("object.head(doc.txt): %v", err)
	}
	v.uploadRPC(t, "doc.txt", "second")

	err = v.b.Call(Ctx(t), "object.promoteVersion", map[string]any{
		"connectionId": v.connID, "bucket": v.bucket, "key": "doc.txt",
		"versionId": first.VersionID,
	}, nil)
	if err != nil {
		t.Fatalf("object.promoteVersion: %v", err)
	}
	got, err := v.downloadRPC(t, "doc.txt")
	if err != nil {
		t.Fatalf("transfer.download(doc.txt): %v", err)
	}
	if got != "first" {
		t.Errorf("transfer.download(doc.txt) = %q, want %q", got, "first")
	}
	ref := s3x.ObjectRef{Bucket: v.bucket, Key: "doc.txt"}
	_, err = s3x.Head(Ctx(t), v.ssec.client, ref, s3x.Access{})
	expectKind(t, "s3x.Head(doc.txt) without a key", err, rpc.KindKeyRequired)
}

func keyedEP(conn, bucket, prefix, keyID string) map[string]any {
	ep := bucketEP(conn, bucket, prefix)
	ep["keyId"] = keyID
	return ep
}

func TestVault_JobCannotExportCustomerKeys(t *testing.T) {
	b := StartBackend(t)
	conn := b.CreateConnection(t, Env{Endpoint: "https://offline.invalid", Region: "us-east-1"}, User{Key: "synthetic", Secret: "synthetic"})
	id := b.importKey(t, "test key", randomBytes(s3x.CustomerKeySize))
	keys := keyedEP(conn, "bucket", "docs", id)
	localSide := local(t.TempDir())
	for _, sides := range []struct{ src, dst map[string]any }{{keys, localSide}, {localSide, keys}} {
		err := b.Call(Ctx(t), "job.create", map[string]any{"name": "encrypted", "mode": "copy",
			"source": sides.src, "dest": sides.dst}, nil)
		expectDetail(t, "job.create with customer key", err, rpc.KindValidation, "jobSseCUnsafeRedirect")
	}
}

// A folder that once got an object under a customer key refuses a job
// without a key with what the user can do (jobs cannot use keys on S3), and
// accepts it again once that object was deleted by another tool: the few
// remembered objects are asked again before the refusal.
func TestVault_JobRechecksRememberedKeyObjects(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{})
	path := filepath.Join(t.TempDir(), "payload")
	writeFile(t, path, "secret")
	p := uploadAs(t, "photos/a.jpg", path)
	p["connectionId"], p["bucket"], p["keyId"], p["onConflict"] = v.connID, v.bucket, v.keyID, "replace"
	var up transferList
	if err := v.b.Call(Ctx(t), "transfer.upload", p, &up); err != nil {
		t.Fatal(err)
	}
	if done := v.b.WaitTransfer(t, up.Items[0].ID, 30*time.Second); done.State != "done" {
		t.Fatal(done.Error)
	}
	in := map[string]any{"name": "up", "mode": "copy", "source": local(t.TempDir()),
		"dest": bucketEP(v.connID, v.bucket, "photos")}
	var check struct {
		Field  string         `json:"field"`
		Reason string         `json:"reason"`
		Params map[string]any `json:"params"`
	}
	if err := v.b.Call(Ctx(t), "job.validate", in, &check); err != nil {
		t.Fatalf("job.validate: %v", err)
	}
	if check.Field != "dest" || check.Reason != "jobCustomerKeyObjects" ||
		check.Params["count"] != float64(1) || check.Params["example"] != "photos/a.jpg" {
		t.Fatalf("job.validate = %+v, want dest/jobCustomerKeyObjects, 1 object photos/a.jpg", check)
	}

	_, err := v.ssec.client.DeleteObject(Ctx(t), &s3.DeleteObjectInput{
		Bucket: aws.String(v.bucket), Key: aws.String("photos/a.jpg"),
	})
	if err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	check.Field, check.Reason = "", ""
	if err := v.b.Call(Ctx(t), "job.validate", in, &check); err != nil || check.Reason != "" {
		t.Fatalf("job.validate after the delete elsewhere = %+v, %v; want no problem", check, err)
	}
	if err := v.b.Call(Ctx(t), "job.create", in, nil); err != nil {
		t.Fatalf("job.create after the delete elsewhere: %v", err)
	}
}

// Files can carry distinct keys even with a different default in the bucket.
func TestVault_UploadRemembersKeyForCurrentAndPreviousVersion(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{Versioning: true})
	other := v.b.importKey(t, "other", randomBytes(s3x.CustomerKeySize))
	v.setDefault(t, v.bucket, other)
	path := filepath.Join(t.TempDir(), "payload")
	writeFile(t, path, "one")
	p := uploadAs(t, "doc.txt", path)
	p["connectionId"], p["bucket"], p["keyId"], p["onConflict"] = v.connID, v.bucket, v.keyID, "replace"
	var up transferList
	if err := v.b.Call(Ctx(t), "transfer.upload", p, &up); err != nil {
		t.Fatal(err)
	}
	if done := v.b.WaitTransfer(t, up.Items[0].ID, 30*time.Second); done.State != "done" {
		t.Fatal(done.Error)
	}
	first, err := v.head(t, "doc.txt", "")
	if err != nil || first.VersionID == "" || first.Encryption.KeyID != v.keyID {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	v.uploadRPC(t, "doc.txt", "two")
	if got, err := v.downloadRPC(t, "doc.txt"); err != nil || got != "two" {
		t.Fatalf("current = %q, err=%v", got, err)
	}
	var old objectHead
	if err := v.b.Call(Ctx(t), "object.head", map[string]any{"connectionId": v.connID, "bucket": v.bucket, "key": "doc.txt", "versionId": first.VersionID}, &old); err != nil || old.Encryption.KeyID != v.keyID {
		t.Fatalf("previous=%+v err=%v", old, err)
	}
}

// A running upload holds its key: key.delete refuses it as in use, also once
// the bucket default it was taken from has changed, and frees it when the
// upload is canceled. Nothing of the upload is known yet, so the warning
// about known objects alone would not have stopped the delete.
func TestVault_RunningUploadHoldsItsKey(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{}, "OCTOD_DEBUG_TRANSFER_BPS=65536", "OCTOD_DEBUG_PROGRESS_MS=50")
	v.setDefault(t, v.bucket, v.keyID)
	path := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(path, bytes.Repeat([]byte{7}, 8<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	p := uploadAs(t, "big.bin", path)
	p["connectionId"], p["bucket"] = v.connID, v.bucket
	var up transferList
	if err := v.b.Call(Ctx(t), "transfer.upload", p, &up); err != nil || len(up.Items) != 1 {
		t.Fatalf("transfer.upload = %+v, %v", up, err)
	}
	other := v.b.importKey(t, "other", randomBytes(s3x.CustomerKeySize))
	v.setDefault(t, v.bucket, other)
	var keys struct {
		Items []struct {
			ID           string `json:"id"`
			KnownObjects int    `json:"knownObjects"`
		} `json:"items"`
	}
	if err := v.b.Call(Ctx(t), "key.list", nil, &keys); err != nil {
		t.Fatalf("key.list: %v", err)
	}
	for _, k := range keys.Items {
		if k.ID == v.keyID && k.KnownObjects != 0 {
			t.Fatalf("knownObjects of the uploading key = %d, want 0 (nothing finished)", k.KnownObjects)
		}
	}
	err := v.b.Call(Ctx(t), "key.delete", map[string]any{"id": v.keyID}, nil)
	expectDetail(t, "key.delete(uploading key)", err, rpc.KindConflict, "keyInUse")
	if err := v.b.Call(Ctx(t), "transfer.cancel", map[string]any{"id": up.Items[0].ID}, nil); err != nil {
		t.Fatalf("transfer.cancel: %v", err)
	}
	if tr := v.b.WaitTransfer(t, up.Items[0].ID, 30*time.Second); tr.State != "canceled" {
		t.Fatalf("upload after cancel = %+v, want canceled", tr)
	}
	if err := v.b.Call(Ctx(t), "key.delete", map[string]any{"id": v.keyID}, nil); err != nil {
		t.Fatalf("key.delete after the upload ended: %v", err)
	}
}

// keyInspection is the answer of key.check.
type keyInspection struct {
	Format      string `json:"format"`
	Bits        int    `json:"bits"`
	Fingerprint string `json:"fingerprint"`
	Problems    []struct {
		Field  string         `json:"field"`
		Reason string         `json:"reason"`
		Params map[string]any `json:"params"`
	} `json:"problems"`
}

// key.check judges a key as key.import would and keeps nothing: the
// fingerprint it shows is the one import stores, a saved key is a duplicate,
// and the keyring holds only what was imported.
func TestKeyCheck(t *testing.T) {
	b := StartBackend(t)
	raw := randomBytes(s3x.CustomerKeySize)
	text := base64.StdEncoding.EncodeToString(raw)
	b.TrackSecret(text)
	check := func(name string, key string) keyInspection {
		t.Helper()
		var in keyInspection
		if err := b.Call(Ctx(t), "key.check", map[string]any{"name": name, "key": key}, &in); err != nil {
			t.Fatalf("key.check: %v", err)
		}
		return in
	}

	before := check("main", text)
	if before.Format != "base64" || before.Bits != 256 || len(before.Fingerprint) != 16 || len(before.Problems) != 0 {
		t.Fatalf("key.check(new key) = %+v, want base64, 256 bits, a fingerprint, no problems", before)
	}
	var dump map[string]string
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &dump); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	if len(dump) != 0 {
		t.Errorf("keyring after key.check = %d entries, want none", len(dump))
	}

	short := check("main", text[:32])
	if len(short.Problems) != 1 || short.Problems[0].Reason != "keyMaterialLength" ||
		short.Problems[0].Params["wantBits"] != float64(256) {
		t.Errorf("key.check(short key) = %+v, want keyMaterialLength with wantBits 256", short)
	}

	var k struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := b.Call(Ctx(t), "key.import", map[string]any{"name": "main", "key": text}, &k); err != nil {
		t.Fatalf("key.import: %v", err)
	}
	if k.Fingerprint != before.Fingerprint {
		t.Errorf("key.import fingerprint = %s, want %s shown by key.check", k.Fingerprint, before.Fingerprint)
	}

	again := check("main", text)
	var reasons []string
	for _, p := range again.Problems {
		reasons = append(reasons, p.Field+":"+p.Reason)
	}
	if diff := cmp.Diff([]string{"name:keyNameTaken", "key:keyDuplicate"}, reasons); diff != "" {
		t.Errorf("key.check(saved key, taken name) problems mismatch (-want +got):\n%s", diff)
	}
	err := b.Call(Ctx(t), "key.import", map[string]any{"name": "other", "key": text}, nil)
	if e := rpc.AsError(err); e.Kind() != rpc.KindConflict || e.Data.Detail != "keyDuplicate" {
		t.Errorf("key.import(saved key) = %v, want conflict keyDuplicate", err)
	}
}
