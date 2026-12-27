//go:build integration

package itest

import "testing"

// Sync between the two servers of the environment: a second dry run finds
// nothing to do, changes come through as adds, updates and deletes.
func TestSFTP_SyncBetweenServers(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	pathSyncBetween(t, b, sftpSide(t, b, e, e.A), sftpSide(t, b, e, e.B))
}

// Copy and move between SFTP and a local folder, both ways; a move empties
// its source.
func TestSFTP_CopyAndMoveWithLocalFolder(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	pathCopyMoveWithLocal(t, b, sftpSide(t, b, e, e.A), sftpSide(t, b, e, e.B))
}

// A folder with a "\" in its name is synced as the listing names it.
func TestSFTP_JobAtFolderWithBackslash(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	pathBackslashFolder(t, b, sftpSide(t, b, e, e.A))
}

// SFTP to S3 and back: the sync between kinds keeps the content, and a
// second dry run finds nothing to do.
func TestSFTP_SyncWithS3(t *testing.T) {
	e := LoadSFTPEnv(t)
	fx := newFixture(t, BucketOptions{})
	pathSyncWithS3(t, fx, sftpSide(t, fx.b, e, e.A), sftpSide(t, fx.b, e, e.B))
}

// Nested folders of one server are refused, also through two connections;
// a sync from an emptied folder is flagged before it deletes.
func TestSFTP_JobChecks(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	a := sftpSide(t, b, e, e.A)
	same := a
	same.conn = b.CreateSFTPConnection(t, e, e.A)
	pathJobChecks(t, b, a, same)
}

// A connection starting in the login folder and one whose root is a folder
// inside it are one storage: their nested folders are refused before a run.
func TestSFTP_LoginFolderAgainstRoot(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	pathLoginAgainstRoot(t, b, sftpSide(t, b, e, e.A), e.Home, func(root string) string {
		in := e.ConnInput(t, "rooted", e.A)
		Settings(in)["root"] = root
		var c Connection
		if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
			t.Fatalf("connection.create(root %s): %v", root, err)
		}
		return c.ID
	})
}
