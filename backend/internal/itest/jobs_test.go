//go:build integration

package itest

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestJob_CopyMoveDownload(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	_, err := root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("dst/remote-only.txt"), Body: strings.NewReader("r"),
	})
	if err != nil {
		t.Fatalf("PutObject(dst/remote-only.txt): %v", err)
	}

	src := t.TempDir()
	writeFile(t, filepath.Join(src, "one.txt"), "1")
	writeFile(t, filepath.Join(src, "deep/two.txt"), "22")

	// copy never deletes in the destination
	cp := b.createJob(t, "copy", "copy", local(src), bucketEP(conn, bucket, "dst"), nil)
	if p := b.dryRun(t, cp.ID); p.Delete != 0 || p.Add != 2 {
		t.Fatalf("job.dryRun(copy) = %+v, want 2 adds and no deletes", p)
	}
	if got := b.runJob(t, cp.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(copy) = %+v, want state done", got.Run)
	}
	want := []string{"deep/two.txt", "one.txt", "remote-only.txt"}
	if diff := cmp.Diff(want, listKeys(t, root, bucket, "dst/")); diff != "" {
		t.Fatalf("keys after job.run(copy) mismatch (-want +got):\n%s", diff)
	}

	// S3 → local keeps the structure
	down := t.TempDir()
	dl := b.createJob(t, "down", "copy", bucketEP(conn, bucket, "dst"), local(down), nil)
	if got := b.runJob(t, dl.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(down) = %+v, want state done", got.Run)
	}
	if data, _ := os.ReadFile(filepath.Join(down, "deep", "two.txt")); string(data) != "22" {
		t.Fatalf("downloaded deep/two.txt = %q, want %q", data, "22")
	}

	// move removes the local sources (and their empty dirs)
	mv := b.createJob(t, "move", "move", local(src), bucketEP(conn, bucket, "moved"), nil)
	if got := b.runJob(t, mv.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(move) = %+v, want state done", got.Run)
	}
	entries, err := os.ReadDir(src)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadDir(%s): %v", src, err)
	}
	if len(entries) != 0 {
		t.Errorf("source after job.run(move) has %d entries, want none", len(entries))
	}
	want = []string{"deep/two.txt", "one.txt"}
	if diff := cmp.Diff(want, listKeys(t, root, bucket, "moved/")); diff != "" {
		t.Errorf("keys after job.run(move) mismatch (-want +got):\n%s", diff)
	}
}

func TestJob_BucketToBucketAcrossConnections(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	root := e.Client(e.Root)
	srcConn := b.CreateConnection(t, e, e.Root)
	dstConn := b.CreateConnection(t, e, e.Users["scoped"]) // can only write itest-* buckets
	dst := NewBucket(t, root, BucketOptions{})
	j := b.createJob(t, "x", "sync", bucketEP(srcConn, "seed-plain", "nested"), bucketEP(dstConn, dst, "copy"), nil)
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(s3→s3) = %+v, want state done", got.Run)
	}
	want := []string{"a/b/c/d/deep.txt", "a/b/mid.txt", "a/top.txt", "x/other.txt"}
	if diff := cmp.Diff(want, listKeys(t, root, dst, "copy/")); diff != "" {
		t.Fatalf("keys after job.run(s3→s3) mismatch (-want +got):\n%s", diff)
	}
}

func TestJob_AccessDeniedFailsWithFileErrors(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Users["readonly"])
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "x.txt"), "x")
	writeFile(t, filepath.Join(dir, "y.txt"), "y")
	j := b.createJob(t, "denied", "copy", local(dir), bucketEP(conn, "seed-plain", "denied"),
		map[string]any{"retries": 0})
	got := b.runJob(t, j.ID, time.Minute)
	if got.Run.State != "failed" || len(got.Run.Errors) == 0 {
		t.Fatalf("job.run(denied) = %+v, want state failed with file errors", got.Run)
	}
	joined := ""
	for _, fe := range got.Run.Errors {
		joined += fe.Path + ": " + fe.Message + "\n"
	}
	if !strings.Contains(joined, "x.txt") || !strings.Contains(strings.ToLower(joined), "denied") {
		t.Fatalf("job.run(denied) errors:\n%s\nwant x.txt and the reason (denied) named", joined)
	}
}

// Spaces, Cyrillic, a symlink (skipped) and an empty folder in the source.
func TestJob_LocalPaths(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	dir := filepath.Join(t.TempDir(), "Мои документы с пробелами")
	writeFile(t, filepath.Join(dir, "отчёт 2026.txt"), "данные")
	writeFile(t, filepath.Join(dir, "target.txt"), "t")
	if err := os.Symlink(filepath.Join(dir, "target.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Fatalf("Symlink(link.txt): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "empty dir"), 0o755); err != nil {
		t.Fatalf("MkdirAll(empty dir): %v", err)
	}

	j := b.createJob(t, "unicode", "sync", local(dir), bucketEP(conn, bucket, "u"), nil)
	wantAdd := []string{"target.txt", "отчёт 2026.txt"}
	if diff := cmp.Diff(wantAdd, items(b.dryRun(t, j.ID), "add")); diff != "" {
		t.Fatalf("job.dryRun(unicode) adds mismatch, symlinks and empty dirs skipped (-want +got):\n%s",
			diff)
	}
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(unicode) = %+v, want state done", got.Run)
	}
	obj, err := root.GetObject(Ctx(t), &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("u/отчёт 2026.txt")})
	if err != nil {
		t.Fatalf("GetObject(u/отчёт 2026.txt): %v", err)
	}
	data, _ := io.ReadAll(obj.Body)
	obj.Body.Close()
	if string(data) != "данные" {
		t.Errorf("GetObject(u/отчёт 2026.txt) = %q, want %q", data, "данные")
	}

	empty := b.createJob(t, "empty", "sync", local(t.TempDir()), bucketEP(conn, bucket, "empty"), nil)
	if got := b.runJob(t, empty.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(empty source) = %+v, want state done", got.Run)
	}
}

func TestJob_Validation(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	tests := []struct {
		name       string
		giveParams map[string]any
		want       problem
	}{
		{"empty name", map[string]any{
			"name": "", "mode": "sync", "source": local(dir), "dest": bucketEP(conn, bucket, ""),
		}, problem{"name", "jobNameRequired"}},
		{"unknown mode", map[string]any{
			"name": "x", "mode": "mirror", "source": local(dir), "dest": bucketEP(conn, bucket, ""),
		}, problem{"mode", "jobMode"}},
		{"relative source", map[string]any{
			"name": "x", "mode": "sync", "source": local("relative/path"), "dest": bucketEP(conn, bucket, ""),
		}, problem{"source", "jobPathNotAbsolute"}},
		{"local to local", map[string]any{
			"name": "x", "mode": "sync", "source": local(dir), "dest": local(t.TempDir()),
		}, problem{"dest", "jobBothLocal"}},
		{"same prefix", map[string]any{
			"name": "x", "mode": "sync",
			"source": bucketEP(conn, bucket, "a"), "dest": bucketEP(conn, bucket, "a/"),
		}, problem{"dest", "jobSame"}},
		{"unknown connection", map[string]any{
			"name": "x", "mode": "sync", "source": local(dir), "dest": bucketEP("nope", bucket, ""),
		}, problem{"dest", "jobConnectionNotFound"}},
		{"no bucket", map[string]any{
			"name": "x", "mode": "sync", "source": local(dir), "dest": bucketEP(conn, "", ""),
		}, problem{"dest", "jobBucketRequired"}},
		{"too many transfers", map[string]any{
			"name": "x", "mode": "sync", "source": local(dir), "dest": bucketEP(conn, bucket, ""),
			"options": map[string]any{"transfers": 100},
		}, problem{"transfers", "jobTransfers"}},
		{"bad filter pattern", map[string]any{
			"name": "x", "mode": "sync", "source": local(dir), "dest": bucketEP(conn, bucket, ""),
			"filters": map[string]any{"exclude": []string{"[abc"}},
		}, problem{"filters.exclude", "jobFilterPattern"}},
		{"delete excluded on copy", map[string]any{
			"name": "x", "mode": "copy", "source": local(dir), "dest": bucketEP(conn, bucket, ""),
			"filters": map[string]any{"deleteExcluded": true},
		}, problem{"filters.deleteExcluded", "jobDeleteExcludedMode"}},
		{"missing source", map[string]any{
			"name": "x", "mode": "sync", "source": local(filepath.Join(dir, "gone")),
			"dest": bucketEP(conn, bucket, ""),
		}, problem{"source", "jobSourceNotFound"}},
		{"destination is a file", map[string]any{
			"name": "x", "mode": "copy", "source": bucketEP(conn, bucket, ""),
			"dest": local(fileIn(t, dir)),
		}, problem{"dest", "jobPathNotDirectory"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got problem
			if err := b.Call(Ctx(t), "job.validate", tt.giveParams, &got); err != nil {
				t.Errorf("job.validate: %v", err)
			} else if got != tt.want {
				t.Errorf("job.validate() = %+v, want %+v", got, tt.want)
			}
			expectDetail(t, "job.create", b.Call(Ctx(t), "job.create", tt.giveParams, nil), rpc.KindValidation, tt.want.Reason)
		})
	}
	var ok problem
	err := b.Call(Ctx(t), "job.validate", map[string]any{
		"name": "x", "mode": "sync", "source": local(dir), "dest": bucketEP(conn, bucket, "v/"),
	}, &ok)
	if err != nil {
		t.Fatalf("job.validate(valid job): %v", err)
	}
	if ok != (problem{}) {
		t.Fatalf("job.validate(valid job) = %+v, want no problem", ok)
	}
	// A source folder that goes after the job was saved (an unmounted disk).
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatalf("os.Mkdir(%s): %v", gone, err)
	}
	missing := b.createJob(t, "missing", "sync", local(gone), bucketEP(conn, bucket, ""), nil)
	if err := os.Remove(gone); err != nil {
		t.Fatalf("os.Remove(%s): %v", gone, err)
	}
	expectDetail(t, "job.dryRun", b.Call(Ctx(t), "job.dryRun", map[string]string{"id": missing.ID}, nil),
		rpc.KindValidation, "jobSourceNotFound")

	var list struct {
		Items []job `json:"items"`
	}
	if err := b.Call(Ctx(t), "job.list", nil, &list); err != nil {
		t.Fatalf("job.list: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("job.list() = %d jobs, want 1", len(list.Items))
	}
	if err := b.Call(Ctx(t), "job.delete", map[string]string{"id": missing.ID}, nil); err != nil {
		t.Fatalf("job.delete(%s): %v", missing.ID, err)
	}
}

// rclone cannot detect this itself (the remotes are named SRC and DST), and a
// sync of bucket/a/b/ → bucket/a/ deletes its own source.
func TestJob_OverlapRejected(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	e, b, root, conn, bucket := fx.e, fx.b, fx.root, fx.conn, fx.bucket
	conn2 := b.CreateConnection(t, e, e.Root) // a second connection to the same stand
	_, err := root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("a/b/f.txt"), Body: strings.NewReader("x"),
	})
	if err != nil {
		t.Fatalf("PutObject(a/b/f.txt): %v", err)
	}

	tests := []struct {
		name                 string
		giveSource, giveDest map[string]any
	}{
		{"dest contains source", bucketEP(conn, bucket, "a/b/"), bucketEP(conn, bucket, "a/")},
		{"source contains dest", bucketEP(conn, bucket, "a/"), bucketEP(conn, bucket, "a/b/")},
		{"whole bucket into a prefix", bucketEP(conn, bucket, ""), bucketEP(conn, bucket, "x/")},
		{"other connection, same server", bucketEP(conn, bucket, "a/b/"), bucketEP(conn2, bucket, "a/")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, mode := range []string{"sync", "move"} {
				in := map[string]any{"name": "o", "mode": mode, "source": tt.giveSource, "dest": tt.giveDest}
				expectDetail(t, "job.create", b.Call(Ctx(t), "job.create", in, nil), rpc.KindValidation, "jobOverlap")
			}
		})
	}

	// sibling prefixes are fine; turning one into an overlap on update is not
	j := b.createJob(t, "siblings", "sync", bucketEP(conn, bucket, "a/"), bucketEP(conn, bucket, "ab/"), nil)
	err = b.Call(Ctx(t), "job.update", map[string]any{"id": j.ID, "name": "x", "mode": "sync",
		"source": bucketEP(conn, bucket, "a/b/"), "dest": bucketEP(conn, bucket, "a/")}, nil)
	expectKind(t, "job.update", err, rpc.KindValidation)
	if diff := cmp.Diff([]string{"a/b/f.txt"}, listKeys(t, root, bucket, "")); diff != "" {
		t.Errorf("bucket keys after rejected jobs mismatch (-want +got):\n%s", diff)
	}
}

func fileIn(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "a-file")
	writeFile(t, p, "x")
	return p
}

// A destination folder that does not exist yet is accepted and created by
// the run.
func TestJob_CreatesMissingLocalDestination(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "a.txt"), "a")
	up := b.createJob(t, "up", "copy", local(src), bucketEP(conn, bucket, "in"), nil)
	if got := b.runJob(t, up.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(up) = %+v, want done", got.Run)
	}

	dest := filepath.Join(t.TempDir(), "new", "folder")
	params := map[string]any{"name": "down", "mode": "copy",
		"source": bucketEP(conn, bucket, "in"), "dest": local(dest)}
	var check problem
	if err := b.Call(Ctx(t), "job.validate", params, &check); err != nil {
		t.Fatalf("job.validate: %v", err)
	}
	if check != (problem{}) {
		t.Fatalf("job.validate(missing destination folder) = %+v, want no problem", check)
	}
	down := b.createJob(t, "down", "copy", bucketEP(conn, bucket, "in"), local(dest), nil)
	if got := b.runJob(t, down.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(down) = %+v, want done", got.Run)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(data) != "a" {
		t.Errorf("created destination a.txt = %q, %v, want %q", data, err, "a")
	}
}

// job.list says whether job.run would start each job, and why not.
func TestJob_CanRunInList(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "a")
	s := b.createJob(t, "sync", "sync", local(dir), bucketEP(conn, bucket, "s"), nil)
	c := b.createJob(t, "copy", "copy", local(dir), bucketEP(conn, bucket, "c"), nil)
	listed := func() map[string]job {
		t.Helper()
		var list struct {
			Items []job `json:"items"`
		}
		if err := b.Call(Ctx(t), "job.list", nil, &list); err != nil {
			t.Fatalf("job.list: %v", err)
		}
		out := make(map[string]job, len(list.Items))
		for _, j := range list.Items {
			out[j.ID] = j
		}
		return out
	}
	got := listed()
	if j := got[s.ID]; j.CanRun || j.RunBlocked != "jobNoDryRun" {
		t.Errorf("job.list() sync canRun, runBlocked = %v, %q, want false, jobNoDryRun", j.CanRun, j.RunBlocked)
	}
	if j := got[c.ID]; !j.CanRun || j.RunBlocked != "" {
		t.Errorf("job.list() copy canRun, runBlocked = %v, %q, want true, none", j.CanRun, j.RunBlocked)
	}
	b.dryRun(t, s.ID)
	if j := listed()[s.ID]; !j.CanRun || j.RunBlocked != "" {
		t.Errorf("job.list() sync after a dry run canRun, runBlocked = %v, %q, want true, none",
			j.CanRun, j.RunBlocked)
	}
}
