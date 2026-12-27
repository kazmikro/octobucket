//go:build integration && systemkeyring

package itest

// Runs against the desktop's Secret Service (KWallet / GNOME Keyring), so it
// needs its own tag: go test -tags 'integration systemkeyring'. It removes
// what it writes, also when it fails.

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keyring "github.com/zalando/go-keyring"

	"octobucket/backend/internal/creds"
)

func TestSystemKeyring(t *testing.T) {
	e := LoadEnv(t)
	dir := t.TempDir()
	system := "OCTOD_KEYRING=system"
	b := StartBackendIn(t, dir, system)

	var c Connection
	if err := b.Call(Ctx(t), "connection.create", e.TLSConnInput(t, "keyring", e.Root), &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	connEntry := c.ID + "/secretAccessKey"
	raw := randomBytes(32)
	material := base64.StdEncoding.EncodeToString(raw)
	keyID := b.importKey(t, "keyring-test", raw)
	keyEntry := "key:" + keyID + "/material"
	t.Cleanup(func() {
		_ = keyring.Delete(creds.Service, connEntry)
		_ = keyring.Delete(creds.Service, keyEntry)
	})
	for _, entry := range []string{connEntry, keyEntry} {
		if _, err := keyring.Get(creds.Service, entry); err != nil {
			t.Fatalf("keyring.Get(%s): %v", entry, err)
		}
	}

	bucket := NewBucket(t, newSSECEnv(t).client, BucketOptions{})
	src := filepath.Join(t.TempDir(), "secret.txt")
	writeFile(t, src, "kept in the keyring")
	var up transferList
	err := b.Call(Ctx(t), "transfer.upload", map[string]any{
		"connectionId": c.ID, "bucket": bucket, "prefix": "", "localPath": src, "keyId": keyID,
	}, &up)
	if err != nil {
		t.Fatalf("transfer.upload(secret.txt): %v", err)
	}
	if tr := b.WaitTransfer(t, up.Items[0].ID, 30*time.Second); tr.State != "done" {
		t.Fatalf("transfer.upload(secret.txt) = %+v (%v), want done", tr, tr.Error)
	}
	b.Close()

	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", f.Name(), err)
		}
		for _, secret := range []string{e.Root.Secret, material} {
			if strings.Contains(string(data), secret) {
				t.Errorf("%s contains a secret, want it only in the system keyring", f.Name())
			}
		}
	}

	// A new backend reads both from the keyring alone.
	b = StartBackendIn(t, dir, system)
	var tr Transfer
	err = b.Call(Ctx(t), "transfer.download", map[string]any{
		"connectionId": c.ID, "bucket": bucket, "key": "secret.txt", "folder": t.TempDir(), "keyId": keyID,
	}, &tr)
	if err != nil {
		t.Fatalf("transfer.download(secret.txt) after the restart: %v", err)
	}
	if tr = b.WaitTransfer(t, tr.ID, 30*time.Second); tr.State != "done" {
		t.Fatalf("transfer.download(secret.txt) after the restart = %+v (%v), want done",
			tr, tr.Error)
	}
	if got, _ := os.ReadFile(tr.LocalPath); string(got) != "kept in the keyring" {
		t.Fatalf("downloaded content = %q, want %q", got, "kept in the keyring")
	}

	if err := b.Call(Ctx(t), "connection.delete", map[string]string{"id": c.ID}, nil); err != nil {
		t.Fatalf("connection.delete: %v", err)
	}
	if err := b.Call(Ctx(t), "key.delete", map[string]string{"id": keyID}, nil); err != nil {
		t.Fatalf("key.delete: %v", err)
	}
	for _, entry := range []string{connEntry, keyEntry} {
		if _, err := keyring.Get(creds.Service, entry); !errors.Is(err, keyring.ErrNotFound) {
			t.Errorf("keyring.Get(%s) after the deletes = %v, want ErrNotFound", entry, err)
		}
	}
}
