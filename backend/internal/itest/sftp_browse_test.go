//go:build integration

package itest

import "testing"

// The TestSFTP_ tests run the sftp kind through the backend process against
// the SFTP test environment (deploy/sftp, make sftp-up): the path scenarios
// every kind with paths shares, and what only SFTP has.

// sftpSide creates a connection to addr and a scratch folder on it.
func sftpSide(t *testing.T, b *Backend, e SFTPEnv, addr string) pathSide {
	t.Helper()
	f := e.sftpFiles(t, addr)
	dir := ftpScratch(t, f)
	return pathSide{conn: b.CreateSFTPConnection(t, e, addr), files: f, dir: dir}
}

func TestSFTP_Browse(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	pathBrowse(t, b, sftpSide(t, b, e, e.A))
}

// A canceled upload leaves no partial file behind, and the connection keeps
// working.
func TestSFTP_CancelUpload(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t, "OCTOD_DEBUG_TRANSFER_BPS=1048576", "OCTOD_DEBUG_PROGRESS_MS=50")
	pathCancelUpload(t, b, sftpSide(t, b, e, e.B))
}
