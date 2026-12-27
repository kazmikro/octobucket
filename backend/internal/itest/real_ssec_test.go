//go:build realprovider

package itest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3x"
)

// TestRealSSEC confirms on a real provider the answers the encryption
// statuses are built on: HEAD without a key and with a foreign key must fail
// as keyRequired / keyMismatch, not as a generic 400/403.
func TestRealSSEC(t *testing.T) {
	r, keyA, keyB := setupRealSSEC(t)
	verify := func(keyID string) error {
		return r.call(t, "encryption.verify", map[string]any{
			"key": r.k("ssec/secret.txt"), "keyId": keyID, "remember": true,
		}, nil)
	}

	t.Run("HEAD without a key is keyRequired", func(t *testing.T) {
		err := r.call(t, "object.head", map[string]any{"key": r.k("ssec/secret.txt")}, nil)
		expectKind(t, "object.head", err, rpc.KindKeyRequired)
	})

	t.Run("HEAD with a foreign key is keyMismatch", func(t *testing.T) {
		expectKind(t, "encryption.verify(key B)", verify(keyB), rpc.KindKeyMismatch)
		err := r.call(t, "object.head", map[string]any{"key": r.k("ssec/secret.txt"), "keyId": keyB}, nil)
		expectKind(t, "object.head", err, rpc.KindKeyMismatch)
	})

	t.Run("encryption.check statuses", func(t *testing.T) { testRealSSECCheck(t, r) })

	t.Run("the right key reads it", func(t *testing.T) {
		if err := verify(keyA); err != nil {
			t.Fatalf("encryption.verify(key A): %v", err)
		}
		var h objectHead
		err := r.call(t, "object.head", map[string]any{"key": r.k("ssec/secret.txt")}, &h)
		if err != nil {
			t.Fatalf("object.head with the remembered key: %v", err)
		}
		if h.Encryption.Mode != s3x.EncryptionCustomerKey || h.Encryption.KeyID != keyA {
			t.Errorf("object.head() encryption = %+v, want %s with key A", h.Encryption,
				s3x.EncryptionCustomerKey)
		}
		if got := r.downloadString(t, r.k("ssec/secret.txt"), ""); got != "secret content" {
			t.Errorf("transfer.download(ssec/secret.txt) = %q, want %q", got, "secret content")
		}
	})

	t.Run("multipart upload and download with a key", func(t *testing.T) {
		testRealSSECMultipart(t, r, keyA, keyB)
	})

	t.Run("policy: refuse uploads without SSE-C", func(t *testing.T) {
		testRealSSECPolicy(t, r, keyA)
	})
}

// setupRealSSEC writes ssec/secret.txt with key A and imports keys A and B
// into the backend under test.
func setupRealSSEC(t *testing.T) (r realEnv, keyA, keyB string) {
	t.Helper()
	r = setupReal(t)
	if st := r.caps["sseC"]; st == "unsupported" || st == "disabled" {
		t.Skipf("SSE-C is %s here (%s)", st, r.reasons["sseC"])
	}
	rawA, rawB := randomBytes(s3x.CustomerKeySize), randomBytes(s3x.CustomerKeySize)

	// A second backend writes the object, so the one under test has neither
	// the key nor a remembered answer: its HEAD really goes out without a key.
	writer := StartBackend(t)
	wc := realConnection(t, writer)
	writerKey := writer.importKey(t, "a", rawA)
	src := filepath.Join(t.TempDir(), "secret")
	writeFile(t, src, "secret content")
	var up transferList
	params := uploadAs(t, r.k("ssec/secret.txt"), src)
	params["connectionId"], params["bucket"], params["keyId"] = wc.ID, r.bucket, writerKey
	params["onConflict"] = "replace" // a new key; see testRealSSECMultipart
	err := writer.Call(Ctx(t), "transfer.upload", params, &up)
	if err != nil {
		t.Fatalf("transfer.upload(ssec/secret.txt): %v", err)
	}
	if tr := writer.WaitTransfer(t, up.Items[0].ID, 2*time.Minute); tr.State != "done" {
		t.Fatalf("transfer.upload(ssec/secret.txt) with a key = %+v, %v, want state done\n%s",
			tr, tr.Error, writer.Stderr())
	}
	return r, r.b.importKey(t, "a", rawA), r.b.importKey(t, "b", rawB)
}

func testRealSSECCheck(t *testing.T, r realEnv) {
	plain := filepath.Join(t.TempDir(), "plain")
	writeFile(t, plain, "plain")
	r.upload(t, r.k("ssec/plain.txt"), plain)
	var page listPage
	if err := r.call(t, "object.list", map[string]any{"prefix": r.k("ssec/")}, &page); err != nil {
		t.Fatalf("object.list(ssec/): %v", err)
	}
	objs := make([]map[string]any, 0, len(page.Objects))
	for _, o := range page.Objects {
		objs = append(objs, map[string]any{
			"key": o.Key, "etag": o.ETag, "lastModified": o.LastModified,
		})
	}
	var reply checkReply
	if err := r.call(t, "encryption.check", map[string]any{"objects": objs}, &reply); err != nil {
		t.Fatalf("encryption.check: %v", err)
	}
	got := make(map[string]string, len(reply.Items))
	for _, it := range reply.Items {
		got[it.Key] = "none"
		if it.Encryption != nil {
			got[it.Key] = it.Encryption.Mode
		}
	}
	// Hetzner and AWS may report SSE-S3 on plain objects (default bucket encryption).
	if m := got[r.k("ssec/plain.txt")]; m != s3x.EncryptionNotDetected && m != s3x.EncryptionS3 {
		t.Errorf("encryption.check() plain.txt = %q, want %q or %q", m,
			s3x.EncryptionNotDetected, s3x.EncryptionS3)
	}
	if m := got[r.k("ssec/secret.txt")]; m != s3x.EncryptionNoKey {
		t.Errorf("encryption.check() secret.txt = %q, want %q", m, s3x.EncryptionNoKey)
	}
}

func testRealSSECMultipart(t *testing.T, r realEnv, keyA, keyB string) {
	data := randomBytes(20 << 20) // 2 parts of 16 MiB
	path := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
	var res transferList
	params := uploadAs(t, r.k("ssec/big.bin"), path)
	params["keyId"] = keyA
	// The keys of these tests are new; replace spares providers without the
	// condition (Hetzner: multipart, versioned buckets) the refusal of ask.
	params["onConflict"] = "replace"
	err := r.call(t, "transfer.upload", params, &res)
	if err != nil || len(res.Items) == 0 {
		t.Fatalf("transfer.upload(ssec/big.bin) = %+v, %v, want a transfer", res, err)
	}
	if tr := r.b.WaitTransfer(t, res.Items[0].ID, 10*time.Minute); tr.State != "done" {
		t.Fatalf("transfer.upload(ssec/big.bin) = %+v, %v, want state done", tr, tr.Error)
	}
	err = r.call(t, "object.head", map[string]any{"key": r.k("ssec/big.bin"), "keyId": keyB}, nil)
	expectKind(t, "object.head", err, rpc.KindKeyMismatch)
	if got := r.downloadString(t, r.k("ssec/big.bin"), keyA); sha([]byte(got)) != sha(data) {
		t.Error("transfer.download(ssec/big.bin) with key A differs from the uploaded data")
	}
}

func testRealSSECPolicy(t *testing.T, r realEnv, keyA string) {
	quirks := realQuirks()
	if !quirks.CustomerKeyPolicy() {
		t.Skip("the provider cannot refuse uploads without a key by policy")
	}
	if r.shared() {
		var cur struct {
			Policy string `json:"policy"`
		}
		if err := r.call(t, "bucket.getPolicy", nil, &cur); err != nil {
			t.Fatalf("bucket.getPolicy: %v", err)
		}
		if cur.Policy != "" {
			t.Skipf("%s has a policy of its own", r.bucket)
		}
	}
	resource := s3x.BucketARN(quirks, r.bucket, os.Getenv("OCTO_REAL_REGION")) + "/" + r.k("*")
	policy := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Sid":"RequireCustomerKey",`+
		`"Effect":"Deny","Principal":"*","Action":"s3:PutObject","Resource":[%q],`+
		`"Condition":{"Null":{"s3:x-amz-server-side-encryption-customer-algorithm":"true"}}}]}`,
		resource)
	if err := r.call(t, "bucket.putPolicy", map[string]any{"policy": policy, "revision": r.revision(t, "bucket.getPolicy"),
		"confirmRisks": r.policyConfirmation(t, policy)}, nil); err != nil {
		t.Fatalf("bucket.putPolicy: %v", err)
	}
	t.Cleanup(func() {
		if err := r.call(t, "bucket.deletePolicy", map[string]any{"revision": r.revision(t, "bucket.getPolicy")}, nil); err != nil {
			t.Errorf("bucket.deletePolicy: %v", err)
		}
	})
	plain := filepath.Join(t.TempDir(), "plain")
	writeFile(t, plain, "plain")
	// A new policy can take a few seconds to apply. Every try is a real
	// upload to the provider, hence the long pause instead of waitFor.
	var tr Transfer
	for range 10 {
		tr = r.upload(t, r.k("policy/plain.txt"), plain)
		if tr.State != "done" {
			break
		}
		time.Sleep(3 * time.Second)
	}
	if tr.State == "done" || errKind(tr.Error) != rpc.KindAccessDenied {
		t.Errorf("transfer.upload(policy/plain.txt) without a key = %s, %v, want failed with %s",
			tr.State, tr.Error, rpc.KindAccessDenied)
	}
	var res transferList
	params := uploadAs(t, r.k("policy/secret.txt"), plain)
	params["keyId"] = keyA
	params["onConflict"] = "replace"
	err := r.call(t, "transfer.upload", params, &res)
	if err != nil {
		t.Fatalf("transfer.upload(policy/secret.txt): %v", err)
	}
	if tr := r.b.WaitTransfer(t, res.Items[0].ID, 2*time.Minute); tr.State != "done" {
		t.Errorf("transfer.upload(policy/secret.txt) with a key = %+v, %v, want state done",
			tr, tr.Error)
	}
}

// TestRealSSECBlocked: Amazon S3 blocks SSE-C on new buckets. An upload
// with a key must then say so (detail sseCBlocked), not just "access denied".
func TestRealSSECBlocked(t *testing.T) {
	r := setupReal(t)
	if r.caps["sseC"] != "disabled" || r.reasons["sseC"] != "sseCBlockedByBucket" {
		t.Skipf("the bucket does not block SSE-C: %s (%s)", r.caps["sseC"], r.reasons["sseC"])
	}
	key := r.b.importKey(t, "a", randomBytes(s3x.CustomerKeySize))
	src := filepath.Join(t.TempDir(), "secret")
	writeFile(t, src, "secret content")
	var res transferList
	params := uploadAs(t, r.k("blocked/secret.txt"), src)
	params["keyId"] = key
	params["onConflict"] = "replace"
	err := r.call(t, "transfer.upload", params, &res)
	if err != nil {
		t.Fatalf("transfer.upload(blocked/secret.txt): %v", err)
	}
	tr := r.b.WaitTransfer(t, res.Items[0].ID, 2*time.Minute)
	if tr.State != "failed" || tr.Error == nil || tr.Error.Kind() != rpc.KindAccessDenied ||
		tr.Error.Data.Detail != "sseCBlocked" {
		t.Fatalf("transfer.upload(blocked/secret.txt) with a key = %+v, %v, "+
			"want failed with %s/sseCBlocked", tr, tr.Error, rpc.KindAccessDenied)
	}
}

func TestRealSSECJobRejectsKeyExport(t *testing.T) {
	r := setupReal(t)
	if st := r.caps["sseC"]; st == "unsupported" || st == "disabled" {
		t.Skipf("SSE-C is %s here (%s)", st, r.reasons["sseC"])
	}
	dst := bucketEP(r.conn, r.bucket, r.k("jobs/dest"))
	dst["keyId"] = r.b.importKey(t, "job key", randomBytes(s3x.CustomerKeySize))
	err := r.b.Call(Ctx(t), "job.create", map[string]any{
		"name": "protected job", "mode": "copy", "source": local(t.TempDir()), "dest": dst,
	}, nil)
	expectDetail(t, "job.create", err, rpc.KindValidation, "jobSseCUnsafeRedirect")
}
