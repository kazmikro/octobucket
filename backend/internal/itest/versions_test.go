//go:build integration

package itest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestVersion_EnableAndSuspend(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	if i := v.info(t); i.Versioning != "" {
		t.Fatalf("bucket.info() versioning of a new bucket = %q, want none", i.Versioning)
	}
	set := func(status string) error {
		return v.b.Call(Ctx(t), "bucket.setVersioning",
			map[string]any{"connectionId": v.conn, "bucket": v.bucket, "status": status}, nil)
	}
	if err := set("Enabled"); err != nil {
		t.Fatalf("bucket.setVersioning(Enabled): %v", err)
	}
	if i := v.info(t); i.Versioning != "Enabled" {
		t.Fatalf("bucket.info() versioning = %q, want Enabled", i.Versioning)
	}
	if err := set("Suspended"); err != nil {
		t.Fatalf("bucket.setVersioning(Suspended): %v", err)
	}
	if i := v.info(t); i.Versioning != "Suspended" {
		t.Fatalf("bucket.info() versioning = %q, want Suspended", i.Versioning)
	}
	expectKind(t, "bucket.setVersioning(Off)", set("Off"), rpc.KindInvalidParams)

	locked := newFixture(t, BucketOptions{ObjectLock: true})
	err := locked.b.Call(Ctx(t), "bucket.setVersioning",
		map[string]any{"connectionId": locked.conn, "bucket": locked.bucket, "status": "Suspended"}, nil)
	expectDetail(t, "bucket.setVersioning(Suspended) with object lock", err,
		rpc.KindConflict, "InvalidBucketState")
}

func TestVersion_HistoryOrder(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	ids := []string{v.put(t, "doc.txt", "v1"), v.put(t, "doc.txt", "v2"), v.put(t, "doc.txt", "v3")}
	v.put(t, "doc.txt.bak", "other key with the same prefix")
	h := v.history(t, "doc.txt")
	if len(h) != 3 {
		t.Fatalf("object.listVersions(doc.txt) = %+v, want 3 versions", h)
	}
	gotIDs := []string{h[0].VersionID, h[1].VersionID, h[2].VersionID}
	if diff := cmp.Diff([]string{ids[2], ids[1], ids[0]}, gotIDs); diff != "" {
		t.Errorf("object.listVersions(doc.txt) ids, newest first, mismatch (-want +got):\n%s", diff)
	}
	if !h[0].IsLatest || h[1].IsLatest || h[2].IsLatest || h[0].Size != 2 {
		t.Errorf("object.listVersions(doc.txt) = %+v, want only the first latest, of size 2", h)
	}
	// folder-level "all versions" view: one row per version, folders apart
	v.put(t, "dir/x", "x")
	var p versionPage
	folder := map[string]any{"connectionId": v.conn, "bucket": v.bucket, "prefix": ""}
	if err := v.b.Call(Ctx(t), "object.listVersions", folder, &p); err != nil {
		t.Fatalf("object.listVersions: %v", err)
	}
	if diff := cmp.Diff([]string{"dir/"}, p.Prefixes); diff != "" {
		t.Errorf("object.listVersions(prefix \"\") prefixes mismatch (-want +got):\n%s", diff)
	}
	if len(p.Versions) != 4 {
		t.Errorf("object.listVersions(prefix \"\") = %d versions, want 4", len(p.Versions))
	}
}

func TestVersion_DeleteMarkerAndRestore(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	v.put(t, "a.txt", "first")
	last := v.put(t, "a.txt", "second")
	v.put(t, "keep.txt", "alive")
	v.del(t, "a.txt")

	// Gone from the listing, present in Deleted
	if p := v.b.list(t, v.conn, v.bucket, ""); len(p.Objects) != 1 || p.Objects[0].Key != "keep.txt" {
		t.Fatalf("object.list() after delete = %+v, want only keep.txt", p.Objects)
	}
	d, _ := v.deletedAll(t, "", 0)
	if len(d) != 1 || d[0].Key != "a.txt" || d[0].Markers != 1 || d[0].VersionCount != 2 ||
		d[0].LastVersionID != last || d[0].LastSize != 6 {
		t.Fatalf("object.listDeleted() = %+v, want a.txt with 1 marker, 2 versions, last %s of size 6",
			d, last)
	}
	h := v.history(t, "a.txt")
	if len(h) != 3 || !h[0].IsDeleteMarker || !h[0].IsLatest {
		t.Fatalf("object.listVersions(a.txt) after delete = %+v, want 3 with a latest delete marker", h)
	}

	// Restore brings back the latest data version, without copying
	r := v.restore(t, "a.txt")
	if r.Restored != 1 || len(r.Errors) != 0 {
		t.Fatalf("object.restore(a.txt) = %+v, want 1 restored without errors", r)
	}
	if body := v.mustGet(t, "a.txt"); body != "second" {
		t.Errorf("a.txt after object.restore = %q, want %q", body, "second")
	}
	if h := v.history(t, "a.txt"); len(h) != 2 || h[0].VersionID != last {
		t.Errorf("object.listVersions(a.txt) after object.restore = %+v, want 2, latest %s", h, last)
	}
	if d, _ := v.deletedAll(t, "", 0); len(d) != 0 {
		t.Errorf("object.listDeleted() after object.restore = %+v, want none", d)
	}

	// Delete twice → restore removes every marker on top. RustFS stacks a
	// second marker as AWS does (MinIO did not: the collapsed case is
	// unit-tested in s3x).
	v.del(t, "a.txt")
	v.del(t, "a.txt")
	d, _ = v.deletedAll(t, "", 0)
	if len(d) != 1 || d[0].Markers != 2 {
		t.Fatalf("object.listDeleted() after two deletes = %+v, want a.txt with 2 markers", d)
	}
	if r := v.restore(t, "a.txt"); r.Restored != 1 {
		t.Fatalf("object.restore(a.txt) = %+v, want 1 restored", r)
	}
	if body := v.mustGet(t, "a.txt"); body != "second" {
		t.Errorf("a.txt after the second object.restore = %q, want %q", body, "second")
	}
	if h := v.history(t, "a.txt"); h[0].IsDeleteMarker {
		t.Errorf("object.listVersions(a.txt) = %+v, want no delete marker on top", h)
	}
}

// Delete → re-upload → delete: restore returns the newest upload.
func TestVersion_DeleteReuploadCycle(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	v.put(t, "cfg.yaml", "one")
	v.del(t, "cfg.yaml")
	newest := v.put(t, "cfg.yaml", "two")
	v.del(t, "cfg.yaml")
	d, _ := v.deletedAll(t, "", 0)
	if len(d) != 1 || d[0].VersionCount != 2 || d[0].Markers != 1 || d[0].LastVersionID != newest {
		t.Fatalf("object.listDeleted() = %+v, want cfg.yaml with 2 versions, 1 marker, last %s",
			d, newest)
	}
	v.restore(t, "cfg.yaml")
	if body := v.mustGet(t, "cfg.yaml"); body != "two" {
		t.Errorf("cfg.yaml after object.restore = %q, want %q (the newest upload)", body, "two")
	}
	// the older marker deeper in history stays untouched
	h := v.history(t, "cfg.yaml")
	if len(h) != 3 || h[0].IsDeleteMarker || !h[1].IsDeleteMarker {
		t.Errorf("object.listVersions(cfg.yaml) = %+v, want 3: a version over the older marker", h)
	}
}

// Batch restore with partial success.
func TestVersion_BatchRestore(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	var keys []string
	for i := range 50 {
		k := fmt.Sprintf("batch/k%02d", i)
		keys = append(keys, k)
		v.put(t, k, k)
		v.del(t, k)
	}
	// "another client" already restored two of them
	if r := v.restore(t, keys[3], keys[7]); r.Restored != 2 {
		t.Fatalf("object.restore(%s, %s) = %+v, want 2 restored", keys[3], keys[7], r)
	}
	// a key whose data versions were purged: only a delete marker is left
	ghostData := v.put(t, "batch/ghost", "data")
	v.del(t, "batch/ghost")
	purge := map[string]any{
		"connectionId": v.conn, "bucket": v.bucket, "key": "batch/ghost", "versionId": ghostData,
	}
	if err := v.b.Call(Ctx(t), "object.deleteVersion", purge, nil); err != nil {
		t.Fatalf("object.deleteVersion(batch/ghost): %v", err)
	}
	d, _ := v.deletedAll(t, "batch/", 0)
	blocked := make(map[string]string, len(d))
	for _, item := range d {
		blocked[item.Key] = item.RestoreBlocked
	}
	if blocked["batch/ghost"] != "noVersions" || blocked[keys[0]] != "" {
		t.Errorf("object.listDeleted(batch/) restoreBlocked = %v, want batch/ghost noVersions, "+
			"%s none", blocked, keys[0])
	}
	r := v.restore(t, append(keys, "batch/ghost", "batch/never-existed")...)
	if r.Restored != 48 {
		t.Errorf("object.restore() restored %d, want 48 (%+v)", r.Restored, r)
	}
	reasons := make(map[string]string, len(r.Skipped))
	for _, s := range r.Skipped {
		reasons[s.Key] = s.Reason
	}
	if reasons[keys[3]] != "notDeleted" || reasons[keys[7]] != "notDeleted" ||
		reasons["batch/ghost"] != "noVersions" || reasons["batch/never-existed"] != "notDeleted" {
		t.Errorf("object.restore() skipped = %+v, want %s and %s notDeleted, "+
			"batch/ghost noVersions, batch/never-existed notDeleted", r.Skipped, keys[3], keys[7])
	}
	if p := v.b.list(t, v.conn, v.bucket, "batch/"); len(p.Objects) != 50 {
		t.Errorf("object.list(batch/) after object.restore = %d objects, want 50", len(p.Objects))
	}
}

func TestVersion_SuspendedNullVersion(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	keepID := v.put(t, "s.txt", "versioned")
	suspend := map[string]any{"connectionId": v.conn, "bucket": v.bucket, "status": "Suspended"}
	if err := v.b.Call(Ctx(t), "bucket.setVersioning", suspend, nil); err != nil {
		t.Fatalf("bucket.setVersioning(Suspended): %v", err)
	}
	v.put(t, "s.txt", "null-1")
	v.put(t, "s.txt", "null-2") // overwrites the null version
	h := v.history(t, "s.txt")
	if len(h) != 2 || h[0].VersionID != "null" || h[1].VersionID != keepID {
		t.Errorf("object.listVersions(s.txt) = %+v, want the null version over %s", h, keepID)
	}
	if body := v.mustGet(t, "s.txt"); body != "null-2" {
		t.Errorf("s.txt = %q, want %q", body, "null-2")
	}
}

func TestVersion_Pagination(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	ctx := context.Background()
	parallel(t, 1500, func(i int) error {
		_, err := v.root.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(v.bucket), Key: aws.String("hot.log"), Body: strings.NewReader(fmt.Sprint(i)),
		})
		return err
	})
	v.put(t, "hot.log.1", "neighbour key")
	h := v.history(t, "hot.log")
	ids := make(map[string]bool, len(h))
	for _, x := range h {
		if x.Key != "hot.log" || ids[x.VersionID] {
			t.Fatalf("object.listVersions(hot.log) entry %+v, want a new version of hot.log", x)
		}
		ids[x.VersionID] = true
	}
	if len(ids) != 1500 {
		t.Errorf("object.listVersions(hot.log) = %d versions, want 1500", len(ids))
	}

	parallel(t, 1200, func(i int) error {
		k := fmt.Sprintf("gone/%04d", i)
		_, err := v.root.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(v.bucket), Key: aws.String(k), Body: strings.NewReader("x"),
		})
		if err != nil {
			return err
		}
		_, err = v.root.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(v.bucket), Key: aws.String(k)})
		return err
	})
	d, calls := v.deletedAll(t, "gone/", 500)
	keys := make(map[string]bool, len(d))
	for _, x := range d {
		if keys[x.Key] {
			t.Fatalf("object.listDeleted(gone/) returned %s twice", x.Key)
		}
		keys[x.Key] = true
	}
	if len(keys) != 1200 || calls < 3 {
		t.Errorf("object.listDeleted(gone/) = %d keys in %d calls, want 1200 in at least 3",
			len(keys), calls)
	}
	// hot.log (not deleted) never shows up, even though its versions span pages
	if all, _ := v.deletedAll(t, "", 1000); len(all) != 1200 {
		t.Errorf("object.listDeleted() = %d keys, want 1200", len(all))
	}
}

func TestVersion_UnversionedBucket(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	v.put(t, "plain.txt", "x")
	v.del(t, "plain.txt")
	if i := v.info(t); i.Versioning != "" {
		t.Errorf("bucket.info() versioning = %q, want none", i.Versioning)
	}
	if d, _ := v.deletedAll(t, "", 0); len(d) != 0 {
		t.Errorf("object.listDeleted() in an unversioned bucket = %+v, want none", d)
	}
}

func TestVersion_ReadonlyCanBrowseNotRestore(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Users["readonly"])
	var p versionPage
	err := b.Call(Ctx(t), "object.listVersions",
		map[string]any{"connectionId": conn, "bucket": "seed-versioned", "key": "config/app.yaml"}, &p)
	if err != nil {
		t.Fatalf("object.listVersions(config/app.yaml) as readonly: %v", err)
	}
	if len(p.Versions) != 4 {
		t.Fatalf("object.listVersions(config/app.yaml) as readonly = %+v, want 4 versions", p)
	}
	var d deletedPage
	err = b.Call(Ctx(t), "object.listDeleted",
		map[string]any{"connectionId": conn, "bucket": "seed-versioned", "prefix": ""}, &d)
	if err != nil {
		t.Fatalf("object.listDeleted as readonly: %v", err)
	}
	if len(d.Items) != 1 {
		t.Errorf("object.listDeleted() as readonly = %+v, want 1 item", d)
	}
	var r restoreResult
	restore := map[string]any{
		"connectionId": conn, "bucket": "seed-versioned", "keys": []string{"config/app.yaml"},
	}
	if err := b.Call(Ctx(t), "object.restore", restore, &r); err != nil {
		t.Fatalf("object.restore(config/app.yaml) as readonly: %v", err)
	}
	if r.Restored != 0 || len(r.Errors) != 1 || r.Errors[0].Kind != rpc.KindAccessDenied {
		t.Errorf("object.restore(config/app.yaml) as readonly = %+v, want one accessDenied error", r)
	}
	err = b.Call(Ctx(t), "object.deleteVersion", map[string]any{
		"connectionId": conn, "bucket": "seed-versioned", "key": "config/app.yaml",
		"versionId": p.Versions[1].VersionID,
	}, nil)
	expectKind(t, "object.deleteVersion(config/app.yaml) as readonly", err, rpc.KindAccessDenied)
}
