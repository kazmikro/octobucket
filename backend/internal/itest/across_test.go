//go:build integration

package itest

import (
	"testing"
)

// Copies and moves between connections of different kinds: the objects pass
// through the backend's computer.
func TestCopy_AcrossConnections(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	s3 := func(root string) acrossEnd {
		return acrossEnd{name: "s3", conn: v.conn, bucket: v.bucket, root: root,
			store: s3Store{c: v.root, bucket: v.bucket}}
	}
	sftp := func(t *testing.T) acrossEnd {
		e := LoadSFTPEnv(t)
		f := e.sftpFiles(t, e.A)
		return acrossEnd{name: "sftp", conn: v.b.CreateSFTPConnection(t, e, e.A),
			root: ftpScratch(t, f) + "/", store: filesStore{f: f}}
	}
	ftp := func(t *testing.T) acrossEnd {
		e := LoadFTPEnv(t)
		f := e.ftpFiles(t, e.A)
		return acrossEnd{name: "ftp", conn: v.b.CreateFTPConnection(t, e, e.A, "explicit"),
			root: ftpScratch(t, f) + "/", store: filesStore{f: f}}
	}
	// Above the part size of S3 uploads: into a bucket it goes in parts.
	big := acrossOptions{big: 20 << 20}
	t.Run("s3 to sftp", func(t *testing.T) { v.b.testCopyAcross(t, s3("c1/"), sftp(t), big) })
	t.Run("sftp to s3", func(t *testing.T) { v.b.testCopyAcross(t, sftp(t), s3("c2/"), big) })
	t.Run("s3 to ftp", func(t *testing.T) { v.b.testCopyAcross(t, s3("c3/"), ftp(t), big) })
	t.Run("ftp to s3", func(t *testing.T) { v.b.testCopyAcross(t, ftp(t), s3("c4/"), big) })
	t.Run("sftp to ftp", func(t *testing.T) { v.b.testCopyAcross(t, sftp(t), ftp(t), big) })
	t.Run("ftp to sftp", func(t *testing.T) { v.b.testCopyAcross(t, ftp(t), sftp(t), big) })
}
