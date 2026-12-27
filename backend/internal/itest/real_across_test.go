//go:build realprovider

package itest

import (
	"encoding/hex"
	"os"
	"testing"
)

// Copies between connections with a real bucket on one side: an SFTP server
// of deploy/sftp (when it runs) and a second provider (OCTO_PEER_PROVIDER,
// OCTO_PEER_KEY, … as OCTO_REAL_*; OCTO_PEER_BUCKET optional). The peer's
// bucket is made and deleted as the real one is.
func testRealAcross(t *testing.T, r realEnv) {
	c, err := realS3Client()
	if err != nil {
		t.Fatalf("realS3Client: %v", err)
	}
	real := func(root string) acrossEnd {
		return acrossEnd{name: os.Getenv("OCTO_REAL_PROVIDER"), conn: r.conn, bucket: r.bucket,
			root: r.k(root), store: s3Store{c: c, bucket: r.bucket}}
	}
	// Above the part size of S3 uploads: into a bucket it goes in parts.
	opts := acrossOptions{big: 20 << 20}

	t.Run("sftp", func(t *testing.T) {
		e := LoadSFTPEnv(t)
		f := e.sftpFiles(t, e.A)
		conn := r.b.CreateSFTPConnection(t, e, e.A)
		sftp := func() acrossEnd {
			return acrossEnd{name: "sftp", conn: conn, root: ftpScratch(t, f) + "/", store: filesStore{f: f}}
		}
		r.b.testCopyAcross(t, real("across-sftp-1/"), sftp(), opts)
		r.b.testCopyAcross(t, sftp(), real("across-sftp-2/"), opts)

		// A key that is no path as it stands is not written as a file.
		from, to := real("across-odd/"), sftp()
		from.store.put(t, from.root+"a//b.txt", []byte("odd"))
		from.store.put(t, from.root+"ok.txt", []byte("ok"))
		got := r.b.copyDone(t, from.params(to, from.root, []string{from.root + "a//b.txt", from.root + "ok.txt"},
			nil, to.root, "copy"), "")
		if got.Copied != 1 || got.Failed != 1 || len(got.Errors) != 1 || got.Errors[0].Detail != "copyKeyNotPath" {
			t.Errorf("copy.start(a key with //) = %+v, want ok.txt copied and a//b.txt refused", got)
		}
		checkStore(t, to, map[string][]byte{to.root + "ok.txt": []byte("ok")})
	})

	t.Run("peer provider", func(t *testing.T) {
		provider := os.Getenv(peerVars + "PROVIDER")
		if provider == "" {
			t.Skip("OCTO_PEER_PROVIDER not set")
		}
		pc := realConnectionOf(t, r.b, peerVars)
		name := "octobucket-test-" + hex.EncodeToString(randomBytes(5))
		bucket, prefix := os.Getenv(peerVars+"BUCKET"), ""
		if bucket != "" {
			prefix = name + "/"
			t.Cleanup(func() { deletePrefixOf(t, peerVars, bucket, prefix) })
		} else {
			bucket = name
			createRealBucket(t, r.b, pc.ID, bucket)
		}
		peerClient, err := realS3ClientOf(peerVars)
		if err != nil {
			t.Fatalf("realS3ClientOf(peer): %v", err)
		}
		peer := func(root string) acrossEnd {
			return acrossEnd{name: provider, conn: pc.ID, bucket: bucket, root: prefix + root,
				store: s3Store{c: peerClient, bucket: bucket}}
		}
		r.b.testCopyAcross(t, real("across-peer-1/"), peer("across-1/"), opts)
		r.b.testCopyAcross(t, peer("across-2/"), real("across-peer-2/"), opts)
	})
}
