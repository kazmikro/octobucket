//go:build realprovider

package itest

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
)

// TestReal runs its cases as subtests of one bucket: Hetzner answers requests
// to a bucket that is only minutes old inconsistently, so a bucket per case
// would make them flaky. Each case writes the objects it reads, so any of
// them can run alone with -run.
func TestReal(t *testing.T) {
	r := setupReal(t)
	t.Run("connection test and wrong secret", func(t *testing.T) { testRealConnection(t, r) })
	t.Run("upload and download integrity", func(t *testing.T) { testRealIntegrity(t, r) })
	t.Run("copy and move on the server", func(t *testing.T) { testRealCopyMove(t, r) })
	t.Run("pagination", func(t *testing.T) { testRealPagination(t, r) })
	t.Run("keys with //", func(t *testing.T) { testRealDoubleSlash(t, r) })
	t.Run("delete marker and restore", func(t *testing.T) { testRealRestore(t, r) })
	t.Run("sync dry run equals result", func(t *testing.T) { testRealSync(t, r) })
	t.Run("sync with FTP servers", func(t *testing.T) { testRealFTP(t, r) })
	t.Run("copies between connections", func(t *testing.T) { testRealAcross(t, r) })
	t.Run("lifecycle round trip", func(t *testing.T) { testRealLifecycle(t, r) })
	t.Run("emptying by lifecycle rules", func(t *testing.T) { testRealScheduleEmpty(t, r) })
}

func testRealConnection(t *testing.T, r realEnv) {
	var res testResult
	err := r.b.Call(Ctx(t), "connection.test", map[string]string{"id": r.conn}, &res)
	if err != nil {
		t.Fatalf("connection.test(%s): %v", r.conn, err)
	}
	if res.BucketCount < 1 {
		t.Errorf("connection.test(%s) = %+v, want at least one bucket", r.conn, res)
	}
	var c Connection
	if err := r.b.Call(Ctx(t), "connection.get", map[string]string{"id": r.conn}, &c); err != nil {
		t.Fatalf("connection.get(%s): %v", r.conn, err)
	}
	draft := map[string]any{
		"name": "bad", "provider": c.Provider, "settings": c.Settings,
		"secrets": map[string]any{"secretAccessKey": "definitely-wrong-secret"},
	}
	err = r.b.Call(Ctx(t), "connection.test", map[string]any{"draft": draft}, nil)
	if k := errKind(err); k != rpc.KindAuth && k != rpc.KindAccessDenied {
		t.Fatalf("connection.test(wrong secret) = %v, want kind %s or %s",
			err, rpc.KindAuth, rpc.KindAccessDenied)
	}
}

func testRealIntegrity(t *testing.T, r realEnv) {
	dir := t.TempDir()
	for _, size := range []int{0, 1024, 20 << 20} { // 20 MiB → 2 parts of 16 MiB
		key := r.k(fmt.Sprintf("integrity/%d.bin", size))
		data := r.uploadRandom(t, key, size)
		var tr Transfer
		if err := r.call(t, "transfer.download", map[string]any{"key": key, "folder": dir}, &tr); err != nil {
			t.Fatalf("transfer.download(%s): %v", key, err)
		}
		if done := r.b.WaitTransfer(t, tr.ID, 10*time.Minute); done.State != "done" {
			t.Fatalf("transfer.download(%s) = %+v, want state done", key, done)
		}
		got, _ := os.ReadFile(tr.LocalPath)
		if sha(got) != sha(data) {
			t.Errorf("transfer.download(%s) differs from the %d uploaded bytes", key, size)
		}
	}
}

func testRealCopyMove(t *testing.T, r realEnv) {
	// Larger than the copy limit of setupReal: a multipart copy.
	big, small := r.k("copy-src/big.bin"), r.k("copy-src/small.bin")
	r.uploadRandom(t, big, 20<<20)
	r.uploadRandom(t, small, 1024)
	run := func(mode, prefix, dest string, keys []string) (copyView, error) {
		t.Helper()
		var res copyStarted
		err := r.call(t, "copy.start", map[string]any{
			"prefix": prefix, "keys": keys, "destBucket": r.bucket, "destPrefix": dest,
			"mode": mode, "onConflict": "replace",
		}, &res)
		if err != nil {
			return copyView{}, err
		}
		if res.Copy == nil {
			t.Fatalf("copy.start(%s) = %+v, want a copy", mode, res)
		}
		return r.b.waitCopy(t, res.Copy.ID, 5*time.Minute), nil
	}
	size := func(key string) (int64, error) {
		var h objectHead
		err := r.call(t, "object.head", map[string]any{"key": key}, &h)
		return h.Size, err
	}

	c, err := run("copy", r.k("copy-src/"), r.k("copied/"), []string{big, small})
	if err != nil || c.State != "done" {
		t.Fatalf("copy task = %+v, %v", c, err)
	}
	if c.Copied == 1 && c.Failed == 1 && len(c.Errors) == 1 && c.Errors[0].Key == big && c.Errors[0].Kind == rpc.KindNotImplemented {
		if n, err := size(big); err != nil || n != 20<<20 {
			t.Fatalf("refused multipart copy lost its source: %d %v", n, err)
		}
		_, err := size(r.k("copied/big.bin"))
		expectKind(t, "destination of a refused multipart copy", err, rpc.KindNotFound)
	} else {
		if c.Copied != 2 || c.Failed != 0 {
			t.Fatalf("copy task = %+v", c)
		}
		if n, err := size(r.k("copied/big.bin")); err != nil || n != 20<<20 {
			t.Fatalf("copied big file: %d %v", n, err)
		}
	}
	// A move removes its sources only where the profile has it and the bucket
	// never had versioning; elsewhere both the check and the start refuse it.
	var info bucketInfo
	if err := r.call(t, "bucket.info", nil, &info); err != nil {
		t.Fatalf("bucket.info: %v", err)
	}
	var wantRefusal string
	switch {
	case r.caps["move"] == "unsupported" && r.reasons["move"] != "moveVersionedBucket":
		wantRefusal = "copyMoveUnsupported"
	case info.Versioning != "":
		wantRefusal = "copyMoveVersioned"
	}
	moveKeys := []string{r.k("copied/small.bin")}
	var p problem
	err = r.call(t, "copy.check", map[string]any{
		"prefix": r.k("copied/"), "keys": moveKeys, "destBucket": r.bucket,
		"destPrefix": r.k("moved/"), "mode": "move",
	}, &p)
	if err != nil {
		t.Fatalf("copy.check(move): %v", err)
	}
	if p.Reason != wantRefusal {
		t.Fatalf("copy.check(move) = %+v, want reason %q (move %s, versioning %q)",
			p, wantRefusal, r.caps["move"], info.Versioning)
	}
	c, err = run("move", r.k("copied/"), r.k("moved/"), moveKeys)
	if wantRefusal != "" {
		expectDetail(t, "copy.start(move)", err, rpc.KindValidation, wantRefusal)
		if n, err := size(r.k("copied/small.bin")); err != nil || n != 1024 {
			t.Fatalf("refused move lost its source: %d %v", n, err)
		}
		_, err := size(r.k("moved/small.bin"))
		expectKind(t, "destination of a refused move", err, rpc.KindNotFound)
		return
	}
	if err != nil || c.State != "done" || c.Deleted != 1 {
		t.Fatalf("copy.start(move) = %+v, %v, want state done with 1 deleted", c, err)
	}
	n, err := size(r.k("moved/small.bin"))
	if err != nil {
		t.Fatalf("object.head(moved/small.bin): %v", err)
	}
	if n != 1024 {
		t.Errorf("object.head(moved/small.bin) size = %d, want 1024", n)
	}
	_, err = size(r.k("copied/small.bin"))
	expectKind(t, "object.head(copied/small.bin) after the move", err, rpc.KindNotFound)
}

func testRealPagination(t *testing.T, r realEnv) {
	const n = 1050
	srcDir := t.TempDir()
	for i := range n {
		writeFile(t, filepath.Join(srcDir, fmt.Sprintf("o%04d", i)), "x")
	}
	j := r.b.createJob(t, "many", "copy", local(srcDir), bucketEP(r.conn, r.bucket, r.k("many")),
		map[string]any{"transfers": 16})
	if got := r.b.runJob(t, j.ID, 15*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(many) seeding %d objects = %+v, want state done", n, got.Run)
	}
	seen, token, pages := make(map[string]bool, n), "", 0
	for {
		var p listPage
		if err := r.call(t, "object.list", map[string]any{"prefix": r.k("many/"), "pageToken": token}, &p); err != nil {
			t.Fatalf("object.list(many/) page %d: %v", pages+1, err)
		}
		pages++
		for _, o := range p.Objects {
			if seen[o.Key] {
				t.Fatalf("object.list(many/) returned %s twice", o.Key)
			}
			seen[o.Key] = true
		}
		if token = p.NextToken; token == "" {
			break
		}
	}
	if len(seen) != n || pages != 2 {
		t.Fatalf("object.list(many/) = %d keys in %d pages, want %d in 2", len(seen), pages, n)
	}
}

func testRealDoubleSlash(t *testing.T, r realEnv) {
	if p := os.Getenv("OCTO_REAL_PROVIDER"); p != "aws" && p != "r2" {
		t.Skip("only AWS and R2 store keys with //")
	}
	src := filepath.Join(t.TempDir(), "dbl")
	writeFile(t, src, "double")
	if tr := r.upload(t, r.k("dir//double"), src); tr.State != "done" {
		t.Fatalf("transfer.upload(dir//double) = %+v, want state done", tr)
	}
	var h objectHead
	if err := r.call(t, "object.head", map[string]any{"key": r.k("dir//double")}, &h); err != nil {
		t.Fatalf("object.head(dir//double): %v", err)
	}
	if h.Size != 6 {
		t.Errorf("object.head(dir//double) = %+v, want size 6", h)
	}
}

func testRealRestore(t *testing.T, r realEnv) {
	if r.caps["versioning"] == "unsupported" {
		t.Skip("provider has no versioning")
	}
	r.enableVersioning(t)
	src := filepath.Join(t.TempDir(), "v")
	writeFile(t, src, "version one")
	r.upload(t, r.k("ver/doc.txt"), src)
	writeFile(t, src, "version two!")
	r.upload(t, r.k("ver/doc.txt"), src)
	if err := r.call(t, "object.delete", map[string]any{"keys": []string{r.k("ver/doc.txt")}}, nil); err != nil {
		t.Fatalf("object.delete(ver/doc.txt): %v", err)
	}
	var d deletedPage
	err := r.call(t, "object.listDeleted", map[string]any{"prefix": r.k("ver/")}, &d)
	if err != nil {
		t.Fatalf("object.listDeleted(ver/): %v", err)
	}
	if len(d.Items) != 1 || d.Items[0].VersionCount != 2 {
		t.Fatalf("object.listDeleted(ver/) = %+v, want one item with 2 versions", d)
	}
	var res restoreResult
	if err := r.call(t, "object.restore", map[string]any{"keys": []string{r.k("ver/doc.txt")}}, &res); err != nil {
		t.Fatalf("object.restore(ver/doc.txt): %v", err)
	}
	if res.Restored != 1 {
		t.Fatalf("object.restore(ver/doc.txt) = %+v, want 1 restored", res)
	}
	var h objectHead
	err = r.call(t, "object.head", map[string]any{"key": r.k("ver/doc.txt")}, &h)
	if err != nil {
		t.Fatalf("object.head(ver/doc.txt) after restore: %v", err)
	}
	if h.Size != int64(len("version two!")) {
		t.Errorf("object.head(ver/doc.txt) after restore = %+v, want size %d (version two)",
			h, len("version two!"))
	}
}

func testRealSync(t *testing.T, r realEnv) {
	site := t.TempDir()
	writeFile(t, filepath.Join(site, "index.html"), "<h1>hi</h1>")
	writeFile(t, filepath.Join(site, "css/app.css"), "body{}")
	j := r.b.createJob(t, "site", "sync", local(site), bucketEP(r.conn, r.bucket, r.k("site")), nil)
	if p := r.b.dryRun(t, j.ID); p.Add != 2 {
		t.Fatalf("job.dryRun(site) = %+v, want 2 adds", p)
	}
	if got := r.b.runJob(t, j.ID, 5*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(site) = %+v, want state done", got.Run)
	}
	if p := r.b.dryRun(t, j.ID); p.Add+p.Update+p.Delete != 0 {
		t.Errorf("job.dryRun(site) after the run = %+v, want nothing to do", p)
	}
}

// testRealLifecycle also logs what the provider keeps of a rule.
func testRealLifecycle(t *testing.T, r realEnv) {
	if r.caps["lifecycle"] == "unsupported" {
		t.Skip("provider has no lifecycle API")
	}
	if r.shared() {
		var cur struct {
			Rules []map[string]any `json:"rules"`
		}
		if err := r.call(t, "bucket.getLifecycle", nil, &cur); err != nil {
			t.Fatalf("bucket.getLifecycle: %v", err)
		}
		if len(cur.Rules) > 0 {
			t.Skipf("%s has lifecycle rules of its own", r.bucket)
		}
		t.Cleanup(func() {
			if err := r.call(t, "bucket.deleteLifecycle", nil, nil); err != nil {
				t.Errorf("CLEANUP FAILED — delete the lifecycle rules of %s: %v", r.bucket, err)
			}
		})
	}
	rules := []map[string]any{{
		"id": "tmp", "enabled": true, "prefix": r.k("tmp/"), "expirationDays": 1,
	}}
	if r.params["lifecycle"]["abortIncomplete"] != false {
		rules[0]["abortIncompleteDays"] = 1
	}
	var res warningList
	if err := r.call(t, "bucket.putLifecycle", map[string]any{"rules": rules, "revision": r.revision(t, "bucket.getLifecycle")}, &res); err != nil {
		t.Fatalf("bucket.putLifecycle: %v", err)
	}
	t.Logf("lifecycle warnings from this provider: %v", res.Warnings)

	// What the profile says a rule cannot do is refused before it is
	// sent: a server may store the rule without the filter instead.
	lim := r.params["lifecycle"]
	if lim["tagFilters"] == false {
		tagged := []map[string]any{{
			"id": "tagged", "enabled": true, "prefix": r.k("tmp/"), "expirationDays": 1,
			"tags": map[string]string{"k": "v"},
		}}
		err := r.call(t, "bucket.putLifecycle", map[string]any{"rules": tagged, "revision": r.revision(t, "bucket.getLifecycle")}, nil)
		expectDetail(t, "bucket.putLifecycle(tags)", err, rpc.KindValidation, "ruleTagsUnsupported")
	}
	if lim["noncurrent"] == false {
		old := []map[string]any{{"id": "old", "enabled": true, "noncurrentDays": 1}}
		err := r.call(t, "bucket.putLifecycle", map[string]any{"rules": old, "revision": r.revision(t, "bucket.getLifecycle")}, nil)
		expectDetail(t, "bucket.putLifecycle(noncurrent)", err, rpc.KindValidation,
			"ruleNoncurrentUnsupported")
	}
}

func testRealScheduleEmpty(t *testing.T, r realEnv) {
	if r.caps["lifecycle"] == "unsupported" || r.params["lifecycle"]["emptyByRules"] == false {
		t.Skip("provider cannot empty a bucket by rules")
	}
	if r.shared() {
		t.Skip("would empty the shared bucket")
	}
	var res warningList
	if err := r.call(t, "bucket.scheduleEmpty", nil, &res); err != nil {
		t.Fatalf("bucket.scheduleEmpty: %v", err)
	}
	t.Logf("emptying warnings from this provider: %v", res.Warnings)
	if slices.Contains(res.Warnings, "current") {
		t.Errorf("bucket.scheduleEmpty() warnings = %v, want no %q (objects not expired)",
			res.Warnings, "current")
	}
	var st struct {
		Scheduled bool `json:"scheduled"`
	}
	if err := r.call(t, "bucket.emptyState", nil, &st); err != nil {
		t.Errorf("bucket.emptyState: %v", err)
	} else if !st.Scheduled {
		t.Errorf("bucket.emptyState() = %+v, want scheduled", st)
	}
	if err := r.call(t, "bucket.cancelEmpty", nil, nil); err != nil {
		t.Errorf("bucket.cancelEmpty: %v", err)
	}
}

// testRealFTP syncs a folder of the FTP test environment (make ftp-up) into
// the bucket and from there to the other FTP server, then deletes on the
// first server and syncs the deletion through.
func testRealFTP(t *testing.T, r realEnv) {
	if !FTPEnvUp() {
		t.Skip("FTP test environment not running (make ftp-up)")
	}
	e := LoadFTPEnv(t)
	fa, fb := e.ftpFiles(t, e.A), e.ftpFiles(t, e.B)
	da, db := ftpScratch(t, fa), ftpScratch(t, fb)
	want := ftpSource()
	for p, c := range want {
		ftpPut(t, fa, da+"/src/"+p, c)
	}
	ca := r.b.CreateFTPConnection(t, e, e.A, "explicit")
	cb := r.b.CreateFTPConnection(t, e, e.B, "none")
	up := r.b.createJob(t, "ftp-real", "sync", ftpEP(ca, da+"/src"),
		bucketEP(r.conn, r.bucket, r.k("from-ftp")), nil)
	down := r.b.createJob(t, "real-ftp", "sync", bucketEP(r.conn, r.bucket, r.k("from-ftp")),
		ftpEP(cb, db+"/back"), nil)
	for round := range 2 {
		if p := r.b.dryRun(t, up.ID); round == 0 && p.Add != len(want) {
			t.Fatalf("job.dryRun(ftp to bucket) = %+v, want %d adds", p, len(want))
		}
		if got := r.b.runJob(t, up.ID, 5*time.Minute); got.Run.State != "done" {
			t.Fatalf("job.run(ftp to bucket) = %+v", got.Run)
		}
		if p := r.b.dryRun(t, up.ID); p.Add+p.Update+p.Delete != 0 {
			t.Errorf("job.dryRun(ftp to bucket) after the run = %+v, want nothing to do", p)
		}
		// A fresh plan: the one of the previous round allows no deletes.
		r.b.dryRun(t, down.ID)
		if got := r.b.runJob(t, down.ID, 5*time.Minute); got.Run.State != "done" {
			t.Fatalf("job.run(bucket to ftp) = %+v", got.Run)
		}
		if got := ftpTree(t, fb, db+"/back"); !maps.Equal(got, want) {
			t.Fatalf("round %d: vsftpd = %d files, want the %d of the source", round, len(got), len(want))
		}
		if p := r.b.dryRun(t, down.ID); p.Add+p.Update+p.Delete != 0 {
			t.Errorf("job.dryRun(bucket to ftp) after the run = %+v, want nothing to do", p)
		}
		if err := fa.Remove(Ctx(t), da+"/src/b.txt"); err != nil && round == 0 {
			t.Fatal(err)
		}
		delete(want, "b.txt")
		ftpPut(t, fa, da+"/src/a.txt", "alpha, round 2")
		want["a.txt"] = "alpha, round 2"
	}
}
