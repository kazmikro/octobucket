//go:build integration

package itest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestSync_DryRunMatchesRealSync(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "aaa")
	writeFile(t, filepath.Join(dir, "b.txt"), "bbb")
	writeFile(t, filepath.Join(dir, "same/c.txt"), "ccc")
	j := b.createJob(t, "site", "sync", local(dir), bucketEP(conn, bucket, "site"), nil)

	p := b.dryRun(t, j.ID)
	if diff := cmp.Diff([]string{"a.txt", "b.txt", "same/c.txt"}, items(p, "add")); diff != "" {
		t.Fatalf("job.dryRun() adds mismatch (-want +got):\n%s", diff)
	}
	if p.Update+p.Delete != 0 || p.Bytes != 9 {
		t.Fatalf("job.dryRun() = %+v, want no updates or deletes and 9 bytes", p)
	}
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" || got.Run.Stats.Transfers != 3 {
		t.Fatalf("job.run() = %+v, want done with 3 transfers", got.Run)
	}
	keys := listKeys(t, root, bucket, "site/")
	if diff := cmp.Diff([]string{"a.txt", "b.txt", "same/c.txt"}, keys); diff != "" {
		t.Fatalf("bucket after the first sync mismatch (-want +got):\n%s", diff)
	}

	a := filepath.Join(dir, "a.txt")
	st, err := os.Stat(a)
	if err != nil {
		t.Fatalf("Stat(%s): %v", a, err)
	}
	writeFile(t, a, "aaaa-changed")
	// A distinct mtime without waiting for the clock: a write within the
	// same second keeps it on filesystems with coarse timestamps.
	later := st.ModTime().Add(time.Second)
	if err := os.Chtimes(a, later, later); err != nil {
		t.Fatalf("Chtimes(%s): %v", a, err)
	}
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatalf("Remove(b.txt): %v", err)
	}
	writeFile(t, filepath.Join(dir, "new/d.txt"), "dddd")
	p = b.dryRun(t, j.ID)
	gotOps := map[string][]string{
		"add": items(p, "add"), "update": items(p, "update"), "delete": items(p, "delete"),
	}
	wantOps := map[string][]string{"add": {"new/d.txt"}, "update": {"a.txt"}, "delete": {"b.txt"}}
	if diff := cmp.Diff(wantOps, gotOps); diff != "" {
		t.Fatalf("job.dryRun() after changes mismatch (-want +got):\n%s", diff)
	}
	if p.Same != 1 {
		t.Fatalf("job.dryRun() after changes = %+v, want 1 same", p)
	}
	if want := int64(len("aaaa-changed") + len("dddd")); p.Bytes != want {
		t.Errorf("job.dryRun() bytes = %d, want %d", p.Bytes, want)
	}
	if p.DeletesRecoverable {
		t.Error("job.dryRun() deletesRecoverable = true in an unversioned bucket, want false")
	}
	if got := b.getJob(t, j.ID); got.Plan == nil || got.Plan.Add != 1 {
		t.Errorf("job.get() plan = %+v, want the dry run with 1 add", got.Plan)
	}

	got := b.runJob(t, j.ID, time.Minute)
	if got.Run.State != "done" || got.Run.Stats.Deletes != 1 || got.Plan != nil {
		t.Fatalf("job.run() = %+v (plan %v), want done with 1 delete and the plan used up",
			got.Run, got.Plan)
	}
	p = b.dryRun(t, j.ID)
	if p.Add+p.Update+p.Delete != 0 || p.Same != 3 || len(p.Items) != 0 {
		t.Fatalf("job.dryRun() after the sync = %+v, want nothing to do and 3 same", p)
	}
}

// Deletes of a sync in a versioned bucket become restorable delete markers.
func TestSync_DeletesAreRestorable(t *testing.T) {
	fx := newFixture(t, BucketOptions{Versioning: true})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "keep.txt"), "k")
	writeFile(t, filepath.Join(dir, "gone.txt"), "will be deleted")
	j := b.createJob(t, "v", "sync", local(dir), bucketEP(conn, bucket, ""), nil)
	b.runJob(t, j.ID, time.Minute)
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatalf("Remove(gone.txt): %v", err)
	}
	p := b.dryRun(t, j.ID)
	if p.Delete != 1 || !p.DeletesRecoverable {
		t.Fatalf("job.dryRun() = %+v, want 1 recoverable delete", p)
	}
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run() = %+v, want done", got.Run)
	}
	var d deletedPage
	listDeleted := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": ""}
	if err := b.Call(Ctx(t), "object.listDeleted", listDeleted, &d); err != nil {
		t.Fatalf("object.listDeleted: %v", err)
	}
	if len(d.Items) != 1 || d.Items[0].Key != "gone.txt" {
		t.Fatalf("object.listDeleted() = %+v, want only gone.txt", d.Items)
	}
	var r restoreResult
	restore := map[string]any{"connectionId": conn, "bucket": bucket, "keys": []string{"gone.txt"}}
	if err := b.Call(Ctx(t), "object.restore", restore, &r); err != nil {
		t.Fatalf("object.restore(gone.txt): %v", err)
	}
	if r.Restored != 1 {
		t.Fatalf("object.restore(gone.txt) = %+v, want 1 restored", r)
	}
}

func TestSync_ChecksumDetectsSameSizeSameMtime(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	f := filepath.Join(dir, "same-size.txt")
	writeFile(t, f, "AAAA")
	j := b.createJob(t, "sum", "sync", local(dir), bucketEP(conn, bucket, ""), nil)
	b.runJob(t, j.ID, time.Minute)
	st, err := os.Stat(f)
	if err != nil {
		t.Fatalf("Stat(%s): %v", f, err)
	}
	writeFile(t, f, "BBBB")
	if err := os.Chtimes(f, st.ModTime(), st.ModTime()); err != nil {
		t.Fatalf("Chtimes(%s): %v", f, err)
	}

	if p := b.dryRun(t, j.ID); p.Update != 0 {
		t.Fatalf("job.dryRun() by size and mtime = %+v, want no updates", p)
	}
	b.updateJob(t, j.ID, "sum", "sync", local(dir), bucketEP(conn, bucket, ""),
		map[string]any{"checksum": true})
	if p := b.dryRun(t, j.ID); p.Update != 1 {
		t.Fatalf("job.dryRun() by checksum = %+v, want 1 update", p)
	}
}

// A sync deletes at most what its dry run showed.
func TestSync_DeleteGuard(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	dir := t.TempDir()
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		writeFile(t, filepath.Join(dir, f), f)
	}
	j := b.createJob(t, "guard", "sync", local(dir), bucketEP(conn, bucket, "g/"), nil)

	expectDetail(t, "job.run without a dry run",
		b.Call(Ctx(t), "job.run", map[string]string{"id": j.ID}, nil),
		rpc.KindConflict, "jobNoDryRun")
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run() = %+v, want done", got.Run)
	}

	// The dry run shows no deletions, then the source empties (an unmounted
	// disk): the run must not delete anything.
	if p := b.dryRun(t, j.ID); p.Delete != 0 || p.SourceEmpty {
		t.Fatalf("job.dryRun() = %+v, want no deletes and a source that is not empty", p)
	}
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			t.Fatalf("Remove(%s): %v", f, err)
		}
	}
	if err := b.Call(Ctx(t), "job.run", map[string]string{"id": j.ID}, nil); err != nil {
		t.Fatalf("job.run(%s): %v", j.ID, err)
	}
	got := b.waitJob(t, j.ID, time.Minute)
	if got.Run.State != "failed" || got.Run.Detail != "jobMaxDeleteReached" {
		t.Errorf("job.run() over a stale plan = %+v, want failed with jobMaxDeleteReached", got.Run)
	}
	keys := listKeys(t, root, bucket, "g/")
	if diff := cmp.Diff([]string{"a.txt", "b.txt", "c.txt"}, keys); diff != "" {
		t.Errorf("bucket after a run over a stale plan mismatch (-want +got):\n%s", diff)
	}

	if p := b.dryRun(t, j.ID); p.Delete != 3 || !p.SourceEmpty || p.ConfirmReason != "jobSourceEmpty" {
		t.Fatalf("job.dryRun() of an empty source = %+v, want 3 deletes, sourceEmpty "+
			"and confirmReason jobSourceEmpty", p)
	}
	// No threshold is set, and still the deletions need the number.
	for _, confirm := range []int{0, 2} {
		expectDetail(t, fmt.Sprintf("job.run(empty source, confirmDeletes %d)", confirm),
			b.Call(Ctx(t), "job.run", map[string]any{"id": j.ID, "confirmDeletes": confirm}, nil),
			rpc.KindConflict, "jobSourceEmpty")
	}
	if diff := cmp.Diff([]string{"a.txt", "b.txt", "c.txt"}, listKeys(t, root, bucket, "g/")); diff != "" {
		t.Errorf("bucket after refused runs mismatch (-want +got):\n%s", diff)
	}
	if err := b.Call(Ctx(t), "job.run", map[string]any{"id": j.ID, "confirmDeletes": 3}, nil); err != nil {
		t.Fatalf("job.run(empty source, confirmDeletes 3): %v", err)
	}
	if got := b.waitJob(t, j.ID, time.Minute); got.Run.State != "done" || got.Run.Stats.Deletes != 3 {
		t.Errorf("job.run(empty source, confirmDeletes 3) = %+v, want done with 3 deletes", got.Run)
	}
	if keys := listKeys(t, root, bucket, "g/"); len(keys) != 0 {
		t.Errorf("bucket after the confirmed sync = %v, want empty", keys)
	}
}

// A dry run older than MaxPlanAge is refused. The test ages it by editing
// jobs.json while the backend is stopped.
func TestSync_StaleDryRunRefused(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "a")
	j := b.createJob(t, "stale", "sync", local(dir), bucketEP(conn, bucket, "s/"), nil)
	b.dryRun(t, j.ID)

	b.Close()
	path := filepath.Join(b.ConfigDir, "jobs.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(jobs.json): %v", err)
	}
	var f map[string]any
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("Unmarshal(jobs.json): %v", err)
	}
	jobs, ok := f["jobs"].([]any)
	if !ok || len(jobs) == 0 {
		t.Fatalf("jobs.json has no jobs: %s", data)
	}
	first, ok := jobs[0].(map[string]any)
	if !ok {
		t.Fatalf("jobs.json job is not an object: %s", data)
	}
	stored, ok := first["plan"].(map[string]any)
	if !ok {
		t.Fatalf("jobs.json job has no plan: %s", data)
	}
	stored["at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if data, err = json.Marshal(f); err != nil {
		t.Fatalf("Marshal(jobs.json): %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile(jobs.json): %v", err)
	}
	b2 := StartBackendIn(t, b.ConfigDir)
	expectDetail(t, "job.run with a stale dry run",
		b2.Call(Ctx(t), "job.run", map[string]string{"id": j.ID}, nil),
		rpc.KindConflict, "jobDryRunStale")
	// the expiry is derived from "at" again, not read from the file
	got := b2.getJob(t, j.ID)
	if p := got.Plan; p == nil || time.Until(p.ExpiresAt) > 0 {
		t.Fatalf("job.get() plan = %+v, want one that has expired", p)
	}
	if got.CanRun || got.RunBlocked != "jobDryRunStale" {
		t.Errorf("job.get() canRun, runBlocked = %v, %q, want false, jobDryRunStale", got.CanRun, got.RunBlocked)
	}
}

// A sync over its delete threshold needs the number of deletions.
func TestSync_DeleteThresholdNeedsConfirmation(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	dir := t.TempDir()
	for _, f := range []string{"a.txt", "b.txt", "c.txt", "keep.txt"} {
		writeFile(t, filepath.Join(dir, f), f)
	}
	j := b.createJob(t, "threshold", "sync", local(dir), bucketEP(conn, bucket, "t/"),
		map[string]any{"maxDelete": 2})
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run() = %+v, want done", got.Run)
	}
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			t.Fatalf("Remove(%s): %v", f, err)
		}
	}
	p := b.dryRun(t, j.ID)
	if p.Delete != 3 || !p.OverThreshold {
		t.Fatalf("job.dryRun() = %+v, want 3 deletes over the threshold", p)
	}
	if until := time.Until(p.ExpiresAt); until < 29*time.Minute || until > 30*time.Minute {
		t.Errorf("job.dryRun() expires in %v, want 29-30m", until)
	}
	run := func(confirm int) error {
		params := map[string]any{"id": j.ID}
		if confirm != 0 {
			params["confirmDeletes"] = confirm
		}
		return b.Call(Ctx(t), "job.run", params, nil)
	}
	expectDetail(t, "job.run without confirmDeletes", run(0), rpc.KindConflict, "jobTooManyDeletes")
	expectDetail(t, "job.run(confirmDeletes 2)", run(2), rpc.KindConflict, "jobTooManyDeletes")
	keys := listKeys(t, root, bucket, "t/")
	if diff := cmp.Diff([]string{"a.txt", "b.txt", "c.txt", "keep.txt"}, keys); diff != "" {
		t.Fatalf("bucket after refused runs mismatch (-want +got):\n%s", diff)
	}
	if got := b.getJob(t, j.ID); got.Run.State != "done" || got.Plan == nil {
		t.Fatalf("job.get() after refused runs = %+v, want the last run done and the plan kept", got)
	}

	if err := run(3); err != nil {
		t.Fatalf("job.run(confirmDeletes 3): %v", err)
	}
	if got := b.waitJob(t, j.ID, time.Minute); got.Run.State != "done" || got.Run.Stats.Deletes != 3 {
		t.Fatalf("job.run(confirmDeletes 3) = %+v, want done with 3 deletes", got.Run)
	}
	keys = listKeys(t, root, bucket, "t/")
	if diff := cmp.Diff([]string{"keep.txt"}, keys); diff != "" {
		t.Fatalf("bucket after the confirmed sync mismatch (-want +got):\n%s", diff)
	}
}
