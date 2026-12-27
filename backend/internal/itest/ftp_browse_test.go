//go:build integration

package itest

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The browser on an FTP connection: the methods of S3 objects answer with
// paths as keys and folders as prefixes, without a bucket.

type ftpListing struct {
	Prefixes []string `json:"prefixes"`
	Objects  []struct {
		Key  string `json:"key"`
		Size int64  `json:"size"`
	} `json:"objects"`
}

func (b *Backend) ftpList(t *testing.T, conn, prefix string) (prefixes, keys []string) {
	t.Helper()
	var l ftpListing
	if err := b.Call(Ctx(t), "object.list", map[string]any{"connectionId": conn, "prefix": prefix}, &l); err != nil {
		t.Fatalf("object.list(%s): %v", prefix, err)
	}
	for _, o := range l.Objects {
		keys = append(keys, strings.TrimPrefix(o.Key, prefix))
	}
	for _, p := range l.Prefixes {
		prefixes = append(prefixes, strings.TrimPrefix(p, prefix))
	}
	slices.Sort(prefixes)
	slices.Sort(keys)
	return prefixes, keys
}

type ftpUploadResult struct {
	Items           []Transfer `json:"items"`
	Conflicts       []string   `json:"conflicts"`
	RequiresReplace bool       `json:"requiresReplace"`
}

func (b *Backend) ftpUpload(t *testing.T, conn, prefix, path, onConflict string) ftpUploadResult {
	t.Helper()
	var res ftpUploadResult
	params := map[string]any{"connectionId": conn, "prefix": prefix, "localPath": path}
	if onConflict != "" {
		params["onConflict"] = onConflict
	}
	if err := b.Call(Ctx(t), "transfer.upload", params, &res); err != nil {
		t.Fatalf("transfer.upload(%s into %s): %v", path, prefix, err)
	}
	for _, it := range res.Items {
		if got := b.WaitTransfer(t, it.ID, time.Minute); got.State != "done" {
			t.Fatalf("upload %s = %+v, want done", it.Key, got)
		}
	}
	return res
}

func (b *Backend) ftpCopy(t *testing.T, params map[string]any) copyView {
	t.Helper()
	var started copyStarted
	if err := b.Call(Ctx(t), "copy.start", params, &started); err != nil {
		t.Fatalf("copy.start(%v): %v", params, err)
	}
	if started.Copy == nil {
		t.Fatalf("copy.start(%v) = conflicts %v, want a copy", params, started.Conflicts)
	}
	done := b.waitCopy(t, started.Copy.ID, time.Minute)
	if done.State != "done" || done.Failed != 0 {
		t.Fatalf("copy %v = %+v, want done without failures", params, done)
	}
	return done
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(p)), c)
	}
}

func TestFTP_Browse(t *testing.T) {
	e := LoadFTPEnv(t)
	t.Run("proftpd explicit TLS", func(t *testing.T) { testFTPBrowse(t, e, e.A, "explicit") })
	t.Run("vsftpd plain", func(t *testing.T) { testFTPBrowse(t, e, e.B, "none") })
}

func testFTPBrowse(t *testing.T, e FTPEnv, srv FTPServer, tls string) {
	b := StartBackend(t)
	pathBrowse(t, b, ftpSide(t, b, e, srv, tls))
}

// ftpSide creates a connection to srv and a scratch folder on it.
func ftpSide(t *testing.T, b *Backend, e FTPEnv, srv FTPServer, tls string) pathSide {
	t.Helper()
	f := e.ftpFiles(t, srv)
	dir := ftpScratch(t, f)
	return pathSide{conn: b.CreateFTPConnection(t, e, srv, tls), files: f, dir: dir}
}

// A canceled upload leaves no partial file behind, and the connection keeps
// working.
func TestFTP_CancelUpload(t *testing.T) {
	e := LoadFTPEnv(t)
	b := StartBackend(t, "OCTOD_DEBUG_TRANSFER_BPS=1048576", "OCTOD_DEBUG_PROGRESS_MS=50")
	pathCancelUpload(t, b, ftpSide(t, b, e, e.B, "none"))
}
