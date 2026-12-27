//go:build integration

package itest

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Sync between two different servers: ProFTPD over explicit TLS (MLSD, exact
// times) to vsftpd in plain FTP (LIST, times set with MDTM). A second dry run
// finds nothing to do, changes come through as adds, updates and deletes.
func TestFTP_SyncBetweenServers(t *testing.T) {
	e := LoadFTPEnv(t)
	b := StartBackend(t)
	pathSyncBetween(t, b, ftpSide(t, b, e, e.A, "explicit"), ftpSide(t, b, e, e.B, "none"))
}

// Copy and move between FTP and a local folder, both ways; a move empties
// its source.
func TestFTP_CopyAndMoveWithLocalFolder(t *testing.T) {
	e := LoadFTPEnv(t)
	b := StartBackend(t)
	pathCopyMoveWithLocal(t, b, ftpSide(t, b, e, e.A, "implicit"), ftpSide(t, b, e, e.B, "none"))
}

// A folder with a "\" in its name is synced as the listing names it, on a
// server with MLSD and on one with LIST.
func TestFTP_JobAtFolderWithBackslash(t *testing.T) {
	e := LoadFTPEnv(t)
	b := StartBackend(t)
	pathBackslashFolder(t, b, ftpSide(t, b, e, e.A, "explicit"))
	pathBackslashFolder(t, b, ftpSide(t, b, e, e.B, "none"))
}

// FTP to S3 and back: the sync between kinds keeps the content, and a second
// dry run finds nothing to do.
func TestFTP_SyncWithS3(t *testing.T) {
	e := LoadFTPEnv(t)
	fx := newFixture(t, BucketOptions{})
	pathSyncWithS3(t, fx, ftpSide(t, fx.b, e, e.A, "none"), ftpSide(t, fx.b, e, e.B, "none"))
}

// Nested folders of one FTP server are refused, also through two
// connections; a sync from an emptied folder is flagged before it deletes.
func TestFTP_JobChecks(t *testing.T) {
	e := LoadFTPEnv(t)
	b := StartBackend(t)
	a := ftpSide(t, b, e, e.A, "none")
	same := a
	same.conn = b.CreateFTPConnection(t, e, e.A, "explicit")
	pathJobChecks(t, b, a, same)
}

// Skipping TLS verification on one side of a job leaves the other side
// verified: each remote gets the setting for itself, never as a global flag.
// Neither connection here trusts the test CA, so only the insecure side may
// connect.
func TestFTP_InsecureTLSStaysOnItsSide(t *testing.T) {
	e := LoadFTPEnv(t)
	env := LoadEnv(t)
	b := StartBackend(t)
	fa := e.ftpFiles(t, e.A)
	da := ftpScratch(t, fa)
	ftpPut(t, fa, da+"/src/a.txt", "a")
	bucket := NewBucket(t, env.Client(env.Root, WithEndpoint(env.TLSEndpoint),
		WithHTTPClient(HTTPClientWithCA(t, env.CACert))), BucketOptions{})

	ftpConn := func(name string, insecure bool) string {
		in := e.ConnInput(t, name, e.A, "implicit")
		delete(Settings(in), "caCert")
		Settings(in)["insecureTls"] = insecure
		b.TrackSecret(e.Pass)
		var c Connection
		if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
			t.Fatalf("connection.create(%s): %v", name, err)
		}
		return c.ID
	}
	s3Conn := func(name string, insecure bool) string {
		in := env.ConnInput(name, env.Root)
		Settings(in)["endpoint"], Settings(in)["insecureTls"] = env.TLSEndpoint, insecure
		var c Connection
		if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
			t.Fatalf("connection.create(%s): %v", name, err)
		}
		return c.ID
	}
	ftpInsecure, ftpVerified := ftpConn("ftps-insecure", true), ftpConn("ftps-verified", false)
	s3Insecure, s3Verified := s3Conn("s3-insecure", true), s3Conn("s3-verified", false)

	tests := []struct {
		name      string
		giveSrc   map[string]any
		giveDst   map[string]any
		wantState string
	}{
		{"insecure ftp to verified s3", ftpEP(ftpInsecure, da+"/src"),
			bucketEP(s3Verified, bucket, "a"), "failed"},
		{"insecure ftp to insecure s3", ftpEP(ftpInsecure, da+"/src"),
			bucketEP(s3Insecure, bucket, "b"), "done"},
		{"insecure s3 to verified ftp", bucketEP(s3Insecure, bucket, "b"),
			ftpEP(ftpVerified, da+"/dst-a"), "failed"},
		{"insecure s3 to insecure ftp", bucketEP(s3Insecure, bucket, "b"),
			ftpEP(ftpInsecure, da+"/dst-b"), "done"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := b.createJob(t, tt.name, "copy", tt.giveSrc, tt.giveDst,
				map[string]any{"transfers": 1, "retries": 1})
			got := b.runJob(t, j.ID, 2*time.Minute)
			if got.Run.State != tt.wantState {
				t.Fatalf("job.run() = %+v, want state %s", got.Run, tt.wantState)
			}
			if tt.wantState == "failed" && !strings.Contains(fmt.Sprint(got.Run), "certificate") {
				t.Errorf("job.run() = %+v, want it failed on the certificate", got.Run)
			}
		})
	}
	if got := ftpGet(t, fa, da+"/dst-b/a.txt"); got != "a" {
		t.Errorf("a.txt after the copies = %q, want %q", got, "a")
	}
}

// A connection starting in the login folder and one whose root is a folder
// inside it are one storage, on both servers: their nested folders are
// refused before a run.
func TestFTP_LoginFolderAgainstRoot(t *testing.T) {
	e := LoadFTPEnv(t)
	for _, srv := range []FTPServer{e.A, e.B} {
		t.Run(srv.Addr, func(t *testing.T) {
			b := StartBackend(t)
			pathLoginAgainstRoot(t, b, ftpSide(t, b, e, srv, "none"), e.Home, func(root string) string {
				in := e.ConnInput(t, "rooted", srv, "none")
				Settings(in)["root"] = root
				var c Connection
				if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
					t.Fatalf("connection.create(root %s): %v", root, err)
				}
				return c.ID
			})
		})
	}
}
