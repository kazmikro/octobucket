//go:build integration

package itest

import (
	"fmt"
	"os"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3x"
)

// listed returns the objects of the bucket as object.list shows them, by key.
func (v vaultEnv) listed(t *testing.T) map[string]map[string]any {
	t.Helper()
	var page struct {
		Objects []map[string]any `json:"objects"`
	}
	err := v.b.Call(Ctx(t), "object.list",
		map[string]any{"connectionId": v.connID, "bucket": v.bucket, "prefix": ""}, &page)
	if err != nil {
		t.Fatalf("object.list: %v", err)
	}
	out := make(map[string]map[string]any, len(page.Objects))
	for _, o := range page.Objects {
		key, ok := o["key"].(string)
		if !ok {
			t.Fatalf("object.list() = object %v, want a key", o)
		}
		out[key] = o
	}
	return out
}

// check runs encryption.check for every listed object.
func (v vaultEnv) check(t *testing.T) (map[string]checkItem, int) {
	t.Helper()
	var objs []map[string]any
	for _, o := range v.listed(t) {
		objs = append(objs, map[string]any{
			"key": o["key"], "etag": o["etag"], "lastModified": o["lastModified"],
		})
	}
	var reply checkReply
	err := v.b.Call(Ctx(t), "encryption.check",
		map[string]any{"connectionId": v.connID, "bucket": v.bucket, "objects": objs}, &reply)
	if err != nil {
		t.Fatalf("encryption.check: %v", err)
	}
	out := make(map[string]checkItem, len(reply.Items))
	for _, it := range reply.Items {
		out[it.Key] = it
	}
	return out, reply.Requests
}

func mode(it checkItem) string {
	if it.Encryption == nil {
		return "none"
	}
	return it.Encryption.Mode
}

func TestOverview_CheckRemembersAndFollowsTheKeys(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{})
	v.ssec.upload(t, v.bucket, "plain.txt", []byte("plain"), s3x.Access{})
	v.ssec.upload(t, v.bucket, "secret.bin", []byte("secret"), v.access(t))
	otherID := v.b.importKey(t, "other", randomBytes(s3x.CustomerKeySize))

	items, requests := v.check(t)
	if mode(items["plain.txt"]) != s3x.EncryptionNotDetected ||
		mode(items["secret.bin"]) != s3x.EncryptionNoKey {
		t.Fatalf("encryption.check() without a default key = %+v, want plain.txt %s, secret.bin %s",
			items, s3x.EncryptionNotDetected, s3x.EncryptionNoKey)
	}
	if requests != 2 {
		t.Errorf("encryption.check() made %d requests, want 2", requests)
	}
	if _, requests = v.check(t); requests != 0 {
		t.Errorf("second encryption.check() made %d requests, want 0 (remembered)", requests)
	}
	// The listing now carries the remembered answers.
	if enc, ok := v.listed(t)["secret.bin"]["encryption"].(map[string]any); !ok ||
		enc["mode"] != s3x.EncryptionNoKey {
		t.Errorf("object.list() secret.bin encryption = %v, want mode %s",
			v.listed(t)["secret.bin"]["encryption"], s3x.EncryptionNoKey)
	}

	v.setDefault(t, v.bucket, otherID)
	items, requests = v.check(t)
	if mode(items["secret.bin"]) != s3x.EncryptionKeyMismatch || requests == 0 {
		t.Fatalf("encryption.check() with a wrong default key = %s after %d requests, "+
			"want %s after some", mode(items["secret.bin"]), requests, s3x.EncryptionKeyMismatch)
	}
	if !items["plain.txt"].Cached {
		t.Error("encryption.check() plain.txt cached = false, want true")
	}

	v.setDefault(t, v.bucket, v.keyID)
	items, _ = v.check(t)
	got := items["secret.bin"]
	if mode(got) != s3x.EncryptionCustomerKey || got.Encryption.KeyID != v.keyID {
		t.Fatalf("encryption.check() with the right default key = %+v, want %s with key %s",
			got.Encryption, s3x.EncryptionCustomerKey, v.keyID)
	}

	// Rewritten without a key: the remembered answer no longer applies.
	v.ssec.upload(t, v.bucket, "secret.bin", []byte("now plain"), s3x.Access{})
	if _, ok := v.listed(t)["secret.bin"]["encryption"]; ok {
		t.Error("object.list() after the rewrite shows the encryption of the old content, want none")
	}
	items, _ = v.check(t)
	if got := mode(items["secret.bin"]); got != s3x.EncryptionNotDetected {
		t.Errorf("encryption.check() after the rewrite = %s, want %s", got, s3x.EncryptionNotDetected)
	}
}

func TestOverview_UploadsWithAKeyAreKnownAtOnce(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{})
	v.setDefault(t, v.bucket, v.keyID)
	v.uploadRPC(t, "doc.txt", "secret")

	enc, ok := v.listed(t)["doc.txt"]["encryption"].(map[string]any)
	if !ok || enc["mode"] != s3x.EncryptionCustomerKey || enc["keyId"] != v.keyID {
		t.Fatalf("object.list() after the upload: encryption = %v, want %s with key %s",
			enc, s3x.EncryptionCustomerKey, v.keyID)
	}
	if _, requests := v.check(t); requests != 0 {
		t.Errorf("encryption.check() made %d requests for an object this application wrote, want 0",
			requests)
	}
}

func TestOverview_VerifyRemembersTheKeyOfAVersion(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{Versioning: true})
	v.ssec.upload(t, v.bucket, "doc.txt", []byte("old"), v.access(t))
	ref := s3x.ObjectRef{Bucket: v.bucket, Key: "doc.txt"}
	old, err := s3x.Head(Ctx(t), v.ssec.client, ref, v.access(t))
	if err != nil {
		t.Fatalf("s3x.Head(doc.txt): %v", err)
	}
	v.ssec.upload(t, v.bucket, "doc.txt", []byte("new, plain"), s3x.Access{})
	otherID := v.b.importKey(t, "other", randomBytes(s3x.CustomerKeySize))
	verify := func(keyID string) error {
		return v.b.Call(Ctx(t), "encryption.verify", map[string]any{
			"connectionId": v.connID, "bucket": v.bucket, "key": "doc.txt",
			"versionId": old.VersionID, "keyId": keyID, "remember": true,
		}, nil)
	}
	download := func() (string, error) {
		t.Helper()
		var tr Transfer
		err := v.b.Call(Ctx(t), "transfer.download", map[string]any{
			"connectionId": v.connID, "bucket": v.bucket, "key": "doc.txt",
			"versionId": old.VersionID, "folder": t.TempDir(),
		}, &tr)
		if err != nil {
			return "", err
		}
		if tr = v.b.WaitTransfer(t, tr.ID, 30*time.Second); tr.State != "done" {
			t.Fatalf("transfer.download(doc.txt@%s) = %+v, want done", old.VersionID, tr)
		}
		data, err := os.ReadFile(tr.LocalPath)
		return string(data), err
	}

	_, err = download()
	expectKind(t, "transfer.download", err, rpc.KindKeyRequired)
	expectKind(t, "encryption.verify(other key)", verify(otherID), rpc.KindKeyMismatch)
	_, err = download()
	expectKind(t, "transfer.download", err, rpc.KindKeyRequired) // a key that did not fit is not remembered

	if err := verify(v.keyID); err != nil {
		t.Fatalf("encryption.verify(%s): %v", v.keyID, err)
	}
	got, err := download()
	if err != nil {
		t.Fatalf("transfer.download with the remembered key: %v", err)
	}
	if got != "old" {
		t.Errorf("transfer.download with the remembered key = %q, want %q", got, "old")
	}
}

func TestOverview_KeyListShowsWhereAKeyIsUsed(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{})
	v.setDefault(t, "", v.keyID)
	v.setDefault(t, v.bucket, v.keyID)
	var list struct {
		Items []struct {
			ID   string `json:"id"`
			Uses []struct {
				ConnID string `json:"connectionId"`
				Bucket string `json:"bucket"`
			} `json:"uses"`
		} `json:"items"`
	}
	if err := v.b.Call(Ctx(t), "key.list", nil, &list); err != nil {
		t.Fatalf("key.list: %v", err)
	}
	if len(list.Items) != 1 || len(list.Items[0].Uses) != 2 {
		t.Fatalf("key.list() = %+v, want one key with 2 uses", list.Items)
	}
	for _, u := range list.Items[0].Uses {
		if u.ConnID != v.connID {
			t.Errorf("key.list() use = %+v, want connection %s", u, v.connID)
		}
	}
}

// scan runs encryption.scan.start and waits for the scan to end.
func (v vaultEnv) scan(t *testing.T, kind string, sampleSize int) scanState {
	t.Helper()
	var sc scanState
	err := v.b.Call(Ctx(t), "encryption.scan.start", map[string]any{
		"connectionId": v.connID, "bucket": v.bucket, "prefix": "", "kind": kind, "sampleSize": sampleSize,
	}, &sc)
	if err != nil {
		t.Fatalf("encryption.scan.start: %v", err)
	}
	var done scanState
	finished := waitFor(t, time.Minute, func() bool {
		var list struct {
			Items []scanState `json:"items"`
		}
		if err := v.b.Call(Ctx(t), "encryption.scan.list", nil, &list); err != nil {
			t.Fatalf("encryption.scan.list: %v", err)
		}
		for _, s := range list.Items {
			if s.ID == sc.ID && s.State != "running" {
				done = s
				return true
			}
		}
		return false
	})
	if !finished {
		t.Fatalf("encryption scan %s did not finish within %v", sc.ID, time.Minute)
	}
	return done
}

func TestOverview_ScanSummaryAndFind(t *testing.T) {
	v := newVaultEnv(t, BucketOptions{})
	for i := range 6 {
		v.ssec.upload(t, v.bucket, fmt.Sprintf("plain/%d.txt", i), []byte("plain"), s3x.Access{})
	}
	v.ssec.upload(t, v.bucket, "secret/a.bin", []byte("secret"), v.access(t))
	v.ssec.upload(t, v.bucket, "secret/b.bin", []byte("secret"), v.access(t))
	v.setDefault(t, v.bucket, v.keyID)

	sample := v.scan(t, "sample", 3)
	if sample.State != "done" || sample.Listed != 8 || sample.Selected != 3 || sample.Checked != 3 {
		t.Fatalf("sample scan = %+v, want done with 8 listed, 3 selected and checked", sample)
	}

	full := v.scan(t, "full", 0)
	if full.State != "done" || full.Listed != 8 || full.Checked != 8 {
		t.Fatalf("full scan = %+v, want done with 8 listed and checked", full)
	}
	if full.Counts[s3x.EncryptionNotDetected] != 6 || full.Counts[s3x.EncryptionCustomerKey] != 2 {
		t.Errorf("full scan counts = %v, want 6 %s and 2 %s",
			full.Counts, s3x.EncryptionNotDetected, s3x.EncryptionCustomerKey)
	}
	if full.Cached != 3 {
		t.Errorf("full scan reused %d answers from the sample, want 3", full.Cached)
	}
	if again := v.scan(t, "full", 0); again.Requests != 0 {
		t.Errorf("second full scan made %d requests, want 0", again.Requests)
	}

	var sum struct {
		Counts map[string]int `json:"counts"`
		Known  int            `json:"known"`
	}
	err := v.b.Call(Ctx(t), "encryption.summary",
		map[string]any{"connectionId": v.connID, "bucket": v.bucket, "prefix": "secret/"}, &sum)
	if err != nil {
		t.Errorf("encryption.summary(secret/): %v", err)
	} else if sum.Known != 2 || sum.Counts[s3x.EncryptionCustomerKey] != 2 {
		t.Errorf("encryption.summary(secret/) = %+v, want 2 known, both %s",
			sum, s3x.EncryptionCustomerKey)
	}

	var found struct {
		Items []struct {
			Key string `json:"key"`
		} `json:"items"`
		Next string `json:"next"`
	}
	err = v.b.Call(Ctx(t), "encryption.find", map[string]any{
		"connectionId": v.connID, "bucket": v.bucket, "prefix": "",
		"mode": s3x.EncryptionNotDetected, "limit": 4,
	}, &found)
	if err != nil {
		t.Fatalf("encryption.find: %v", err)
	}
	if len(found.Items) != 4 || found.Next != "plain/3.txt" {
		t.Errorf("encryption.find(limit 4) = %+v, want 4 items and next plain/3.txt", found)
	}
}

// A scan of 2500 objects is canceled while it runs: it ends as canceled with
// the answers it had, and a second cancel finds nothing running.
func TestOverview_ScanCancel(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Root)
	var sc scanState
	err := b.Call(Ctx(t), "encryption.scan.start", map[string]any{
		"connectionId": conn, "bucket": "seed-plain", "prefix": "many/", "kind": "full",
	}, &sc)
	if err != nil {
		t.Fatalf("encryption.scan.start: %v", err)
	}
	if sc.State != "running" {
		t.Fatalf("encryption.scan.start = %+v, want running", sc)
	}
	if err := b.Call(Ctx(t), "encryption.scan.cancel", map[string]any{"id": sc.ID}, nil); err != nil {
		t.Fatalf("encryption.scan.cancel(%s): %v", sc.ID, err)
	}
	var done scanState
	finished := waitFor(t, time.Minute, func() bool {
		var list struct {
			Items []scanState `json:"items"`
		}
		if err := b.Call(Ctx(t), "encryption.scan.list", nil, &list); err != nil {
			t.Fatalf("encryption.scan.list: %v", err)
		}
		for _, s := range list.Items {
			if s.ID == sc.ID && s.State != "running" {
				done = s
				return true
			}
		}
		return false
	})
	if !finished {
		t.Fatalf("canceled scan %s did not end within %v", sc.ID, time.Minute)
	}
	if done.State != "canceled" || done.Checked >= 2500 {
		t.Errorf("canceled scan = %+v, want canceled before all 2500 were checked", done)
	}
	err = b.Call(Ctx(t), "encryption.scan.cancel", map[string]any{"id": sc.ID}, nil)
	expectMessage(t, "encryption.scan.cancel(ended)", err, rpc.KindConflict, "no check is running for this prefix")
	err = b.Call(Ctx(t), "encryption.scan.cancel", map[string]any{"id": "none"}, nil)
	expectMessage(t, "encryption.scan.cancel(unknown)", err, rpc.KindConflict, "no check is running for this prefix")
	err = b.Call(Ctx(t), "encryption.scan.cancel", map[string]any{}, nil)
	expectKind(t, "encryption.scan.cancel(no id)", err, rpc.KindInvalidParams)
}
