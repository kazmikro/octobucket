//go:build integration

package itest

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

// filteredTree writes a folder where the filters of filterJob select a.jpg
// and photos/x.jpg.
func filteredTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.jpg"), "aaa")
	writeFile(t, filepath.Join(dir, "b.tmp"), "bbb")
	writeFile(t, filepath.Join(dir, "big.jpg"), strings.Repeat("x", 2000))
	writeFile(t, filepath.Join(dir, "node_modules/m.jpg"), "mmm")
	writeFile(t, filepath.Join(dir, "photos/x.jpg"), "xxx")
	writeFile(t, filepath.Join(dir, "notes.txt"), "nnn")
	return dir
}

func filterSettings(deleteExcluded bool) map[string]any {
	return map[string]any{
		"include":        []string{"*.jpg"},
		"exclude":        []string{"*.tmp", "node_modules/**"},
		"maxSizeBytes":   1000,
		"deleteExcluded": deleteExcluded,
	}
}

func (b *Backend) setJobFilters(
	t *testing.T, j job, src, dst, opts, filters map[string]any,
) job {
	t.Helper()
	params := map[string]any{
		"id": j.ID, "name": j.Name, "mode": j.Mode, "source": src, "dest": dst,
		"options": opts, "filters": filters,
	}
	var out job
	if err := b.Call(Ctx(t), "job.update", params, &out); err != nil {
		t.Fatalf("job.update(%s) with filters: %v", j.ID, err)
	}
	return out
}

func TestSync_FiltersDryRunMatchesRealSync(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	dir := filteredTree(t)
	src, dst := local(dir), bucketEP(conn, bucket, "f")
	params := map[string]any{
		"name": "filtered", "mode": "sync", "source": src, "dest": dst,
		"filters": filterSettings(false),
	}
	var j job
	if err := b.Call(Ctx(t), "job.create", params, &j); err != nil {
		t.Fatalf("job.create(filtered): %v", err)
	}
	if j.Filters == nil {
		t.Fatalf("job.create() = %+v, want the filters back", j)
	}

	want := []string{"a.jpg", "photos/x.jpg"}
	p := b.dryRun(t, j.ID)
	if diff := cmp.Diff(want, items(p, "add")); diff != "" {
		t.Fatalf("job.dryRun() adds mismatch (-want +got):\n%s", diff)
	}
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run() = %+v, want done", got.Run)
	}
	if diff := cmp.Diff(want, listKeys(t, root, bucket, "f/")); diff != "" {
		t.Fatalf("bucket after the filtered sync mismatch (-want +got):\n%s", diff)
	}

	// Files the filters exclude are left alone in the destination.
	j = b.setJobFilters(t, j, src, dst, nil, nil)
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run() without filters = %+v, want done", got.Run)
	}
	j = b.setJobFilters(t, j, src, dst, nil, filterSettings(false))
	p = b.dryRun(t, j.ID)
	if p.Add+p.Update+p.Delete != 0 || p.Same != 2 {
		t.Fatalf("job.dryRun() over excluded files = %+v, want nothing to do and 2 same", p)
	}
}

func TestSync_DeleteExcluded(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	dir := filteredTree(t)
	src, dst := local(dir), bucketEP(conn, bucket, "d")
	j := b.createJob(t, "all", "sync", src, dst, nil)
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run() = %+v, want done", got.Run)
	}

	j = b.setJobFilters(t, j, src, dst, map[string]any{"maxDelete": 2}, filterSettings(true))
	p := b.dryRun(t, j.ID)
	wantDeletes := []string{"b.tmp", "big.jpg", "node_modules/m.jpg", "notes.txt"}
	if diff := cmp.Diff(wantDeletes, items(p, "delete")); diff != "" {
		t.Fatalf("job.dryRun() deletes mismatch (-want +got):\n%s", diff)
	}
	if !p.OverThreshold {
		t.Fatalf("job.dryRun() = %+v, want 4 deletes over the threshold of 2", p)
	}
	err := b.Call(Ctx(t), "job.run", map[string]any{"id": j.ID}, nil)
	expectDetail(t, "job.run without confirmDeletes", err, rpc.KindConflict, "jobTooManyDeletes")

	params := map[string]any{"id": j.ID, "confirmDeletes": len(wantDeletes)}
	if err := b.Call(Ctx(t), "job.run", params, nil); err != nil {
		t.Fatalf("job.run(confirmDeletes %d): %v", len(wantDeletes), err)
	}
	if got := b.waitJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run() = %+v, want done", got.Run)
	}
	want := []string{"a.jpg", "photos/x.jpg"}
	if diff := cmp.Diff(want, listKeys(t, root, bucket, "d/")); diff != "" {
		t.Errorf("bucket after deleting excluded files mismatch (-want +got):\n%s", diff)
	}
}
