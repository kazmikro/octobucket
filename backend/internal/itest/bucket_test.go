//go:build integration

package itest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
)

func TestBucket_CreateDelete(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	root := e.Client(e.Root)
	conn := b.CreateConnection(t, e, e.Root)

	plain := BucketName(t)
	t.Cleanup(func() { _ = RemoveBucket(context.Background(), root, plain) })
	if err := b.Call(Ctx(t), "bucket.create", map[string]any{"connectionId": conn, "name": plain}, nil); err != nil {
		t.Fatalf("bucket.create(%s): %v", plain, err)
	}
	var info bucketInfo
	if err := b.Call(Ctx(t), "bucket.info", map[string]any{"connectionId": conn, "bucket": plain}, &info); err != nil {
		t.Fatalf("bucket.info(%s): %v", plain, err)
	}
	if info.ObjectLock || info.Versioning != "" {
		t.Errorf("bucket.info(%s) = %+v, want no object lock and no versioning", plain, info)
	}
	expectDetail(t, "second bucket.create", b.Call(Ctx(t), "bucket.create", map[string]any{"connectionId": conn, "name": plain}, nil), rpc.KindConflict, "bucketExists")
	// with Object Lock asked for, the existing bucket without it is not taken for the new one
	expectDetail(t, "second bucket.create with objectLock", b.Call(Ctx(t), "bucket.create",
		map[string]any{"connectionId": conn, "name": plain, "objectLock": true}, nil), rpc.KindConflict, "bucketExists")
	info = bucketInfo{}
	if err := b.Call(Ctx(t), "bucket.info", map[string]any{"connectionId": conn, "bucket": plain}, &info); err != nil {
		t.Fatalf("bucket.info(%s): %v", plain, err)
	}
	if info.ObjectLock || info.Versioning != "" {
		t.Errorf("bucket.info(%s) after the refused creates = %+v, want it unchanged", plain, info)
	}

	locked := BucketName(t)
	t.Cleanup(func() { _ = RemoveBucket(context.Background(), root, locked) })
	lockedParams := map[string]any{"connectionId": conn, "name": locked, "objectLock": true}
	if err := b.Call(Ctx(t), "bucket.create", lockedParams, nil); err != nil {
		t.Fatalf("bucket.create(%s, objectLock): %v", locked, err)
	}
	info = bucketInfo{}
	if err := b.Call(Ctx(t), "bucket.info", map[string]any{"connectionId": conn, "bucket": locked}, &info); err != nil {
		t.Fatalf("bucket.info(%s): %v", locked, err)
	}
	if !info.ObjectLock || info.Versioning != "Enabled" {
		t.Errorf("bucket.info(%s) = %+v, want object lock and versioning Enabled", locked, info)
	}

	var bl bucketList
	if err := b.Call(Ctx(t), "bucket.list", map[string]string{"connectionId": conn}, &bl); err != nil {
		t.Fatalf("bucket.list: %v", err)
	}
	found := 0
	for _, it := range bl.Items {
		if it.Name == plain || it.Name == locked {
			found++
		}
	}
	if found != 2 {
		t.Errorf("bucket.list() = %+v, want %s and %s among them", bl.Items, plain, locked)
	}

	if err := b.Call(Ctx(t), "bucket.delete", map[string]any{"connectionId": conn, "name": plain}, nil); err != nil {
		t.Fatalf("bucket.delete(%s): %v", plain, err)
	}
	if _, err := root.HeadBucket(Ctx(t), &s3.HeadBucketInput{Bucket: aws.String(plain)}); err == nil {
		t.Errorf("HeadBucket(%s) after bucket.delete succeeded, want an error", plain)
	}
	// Gone, as a HEAD and the bucket list confirm: reported as such, with and
	// without emptying first.
	for _, force := range []bool{false, true} {
		err := b.Call(Ctx(t), "bucket.delete", map[string]any{"connectionId": conn, "name": plain, "force": force}, nil)
		expectDetail(t, fmt.Sprintf("second bucket.delete (force %v)", force), err, rpc.KindNotFound, "bucketNotFound")
	}
}

func TestBucket_NameValidation(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Root)
	tests := []struct {
		giveName   string
		wantReason string
	}{
		{"UPPER", "bucketNameChars"},
		{"a", "bucketNameLength"},
		{"under_score", "bucketNameChars"},
		{"-dash", "bucketNameChars"},
		{"a..b", "bucketNameAdjacent"},
		{"10.0.0.1", "bucketNameIp"},
		// AWS keeps this prefix to itself, RustFS does not.
		{"xn--ok", ""},
	}
	for _, tt := range tests {
		t.Run(tt.giveName, func(t *testing.T) {
			var p problem
			params := map[string]any{"connectionId": conn, "name": tt.giveName}
			if err := b.Call(Ctx(t), "bucket.checkName", params, &p); err != nil {
				t.Errorf("bucket.checkName(%q): %v", tt.giveName, err)
			} else if p.Reason != tt.wantReason {
				t.Errorf("bucket.checkName(%q) reason = %q, want %q", tt.giveName, p.Reason, tt.wantReason)
			}
			if tt.wantReason != "" {
				err := b.Call(Ctx(t), "bucket.create", params, nil)
				expectDetail(t, "bucket.create("+tt.giveName+")", err, rpc.KindValidation, tt.wantReason)
			}
		})
	}

	// The bounds of the length come with the problem, for the client's text.
	var p struct {
		Reason string         `json:"reason"`
		Params map[string]any `json:"params"`
	}
	params := map[string]any{"connectionId": conn, "name": "ab"}
	if err := b.Call(Ctx(t), "bucket.checkName", params, &p); err != nil {
		t.Fatalf("bucket.checkName(ab): %v", err)
	}
	if p.Reason != "bucketNameLength" || p.Params["min"] != float64(3) || p.Params["max"] != float64(63) {
		t.Errorf("bucket.checkName(ab) = %+v, want bucketNameLength with min 3, max 63", p)
	}
}

// A bucket created and deleted outside the app: bucket.list follows, and
// object.list of the deleted one says the bucket is gone (an empty prefix of
// an existing bucket is not an error).
func TestBucket_ChangedElsewhere(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	root := e.Client(e.Root)
	conn := b.CreateConnection(t, e, e.Root)

	listed := func() []string {
		t.Helper()
		var bl bucketList
		if err := b.Call(Ctx(t), "bucket.list", map[string]string{"connectionId": conn}, &bl); err != nil {
			t.Fatalf("bucket.list: %v", err)
		}
		names := make([]string, 0, len(bl.Items))
		for _, it := range bl.Items {
			names = append(names, it.Name)
		}
		return names
	}

	name := NewBucket(t, root, BucketOptions{})
	if !slices.Contains(listed(), name) {
		t.Fatalf("bucket.list() has no %s created outside the app", name)
	}
	b.list(t, conn, name, "nothing-here/")

	if err := RemoveBucket(Ctx(t), root, name); err != nil {
		t.Fatalf("RemoveBucket(%s): %v", name, err)
	}
	if slices.Contains(listed(), name) {
		t.Errorf("bucket.list() still has %s deleted outside the app", name)
	}
	err := b.Call(Ctx(t), "object.list", map[string]any{"connectionId": conn, "bucket": name, "prefix": ""}, nil)
	expectDetail(t, "object.list(deleted bucket)", err, rpc.KindNotFound, "bucketNotFound")
}

func TestBucket_DeleteNonEmpty(t *testing.T) {
	fx := newFixture(t, BucketOptions{Versioning: true})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	ctx := Ctx(t)
	for i := range 3 {
		for v := range 2 {
			_, err := root.PutObject(ctx, &s3.PutObjectInput{
				Bucket: aws.String(bucket), Key: aws.String(fmt.Sprintf("k%d", i)),
				Body: strings.NewReader(fmt.Sprint(v)),
			})
			if err != nil {
				t.Fatalf("PutObject(k%d): %v", i, err)
			}
		}
	}
	_, err := root.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String("k0")}) // delete marker
	if err != nil {
		t.Fatalf("DeleteObject(k0): %v", err)
	}

	expectDetail(t, "bucket.delete(non-empty)", b.Call(ctx, "bucket.delete", map[string]any{"connectionId": conn, "name": bucket}, nil), rpc.KindConflict, "bucketNotEmpty")

	force := map[string]any{"connectionId": conn, "name": bucket, "force": true, "opId": "empty-1"}
	if err := b.Call(ctx, "bucket.delete", force, nil); err != nil {
		t.Fatalf("bucket.delete(force): %v", err)
	}
	if _, err := root.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)}); err == nil {
		t.Errorf("HeadBucket(%s) after bucket.delete(force) succeeded, want an error", bucket)
	}
	if !sawProgress(b, "empty-1") {
		t.Error("bucket.delete(force) sent no operation.progress for opId empty-1")
	}
}

func sawProgress(b *Backend, opID string) bool {
	for {
		select {
		case m := <-b.Notifications():
			if m.Method == "operation.progress" && strings.Contains(string(m.Params), `"opId":"`+opID+`"`) {
				return true
			}
		case <-time.After(500 * time.Millisecond):
			return false
		}
	}
}

// The Stop button of "Empty and Delete": a cancel that arrives while the
// bucket is being emptied ends the request and leaves the bucket in place.
func TestBucket_CancelEmptying(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	parallel(t, 4000, func(i int) error { // several delete batches
		_, err := root.PutObject(context.Background(), &s3.PutObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(fmt.Sprintf("k%04d", i)),
			Body: strings.NewReader("x"),
		})
		return err
	})

	ctx, cancel := context.WithCancel(Ctx(t))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- b.Call(ctx, "bucket.delete", map[string]any{
			"connectionId": conn, "name": bucket, "force": true, "opId": "empty-" + bucket,
		}, nil)
	}()
	for started := false; !started; {
		select {
		case n := <-b.Notifications():
			started = n.Method == "operation.progress" &&
				strings.Contains(string(n.Params), bucket)
		case err := <-done:
			t.Fatalf("bucket.delete(force) = %v before any progress, want it still running", err)
		case <-time.After(30 * time.Second):
			t.Fatal("bucket.delete(force) sent no operation.progress within 30s")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("bucket.delete(force) after cancel = %v, want context.Canceled", err)
	}

	var u objectCount
	count := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": ""}
	if err := b.Call(Ctx(t), "object.count", count, &u); err != nil {
		t.Fatalf("object.count after the cancel: %v", err)
	}
	if u.Objects == 0 || u.Objects >= 4000 {
		t.Errorf("object.count() after the cancel = %d, want some but not all 4000", u.Objects)
	}
}

// Regression: force-deleting a versioned bucket with more than one page of
// versions (found by the real-provider suite) must remove everything.
func TestBucket_ForceDeleteManyVersions(t *testing.T) {
	fx := newFixture(t, BucketOptions{Versioning: true})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	parallel(t, 1300, func(i int) error {
		k := fmt.Sprintf("k%04d", i%700) // 700 keys, some with two versions
		_, err := root.PutObject(context.Background(), &s3.PutObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(k), Body: strings.NewReader("x"),
		})
		return err
	})
	del := map[string]any{
		"connectionId": conn, "bucket": bucket, "prefixes": []string{}, "keys": []string{"k0001", "k0002"},
	}
	if err := b.Call(Ctx(t), "object.delete", del, nil); err != nil {
		t.Fatalf("object.delete: %v", err) // a few delete markers too
	}
	force := map[string]any{"connectionId": conn, "name": bucket, "force": true}
	if err := b.Call(Ctx(t), "bucket.delete", force, nil); err != nil {
		t.Fatalf("bucket.delete(force): %v", err)
	}
	if _, err := root.HeadBucket(Ctx(t), &s3.HeadBucketInput{Bucket: aws.String(bucket)}); err == nil {
		t.Fatalf("HeadBucket(%s) after bucket.delete(force) succeeded, want an error", bucket)
	}
}

func TestBucket_IncompleteUploads(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	ctx := Ctx(t)
	start := func(key string, parts int) string {
		t.Helper()
		up, err := v.root.CreateMultipartUpload(ctx,
			&s3.CreateMultipartUploadInput{Bucket: aws.String(v.bucket), Key: aws.String(key)})
		if err != nil {
			t.Fatalf("CreateMultipartUpload(%s): %v", key, err)
		}
		for n := 1; n <= parts; n++ {
			_, err := v.root.UploadPart(ctx, &s3.UploadPartInput{
				Bucket: aws.String(v.bucket), Key: aws.String(key), UploadId: up.UploadId,
				PartNumber: aws.Int32(int32(n)), Body: strings.NewReader(strings.Repeat("p", 5<<20)),
			})
			if err != nil {
				t.Fatalf("UploadPart(%s, %d): %v", key, n, err)
			}
		}
		return aws.ToString(up.UploadId)
	}
	a := start("abandoned/a.bin", 2)
	start("abandoned/b.bin", 1)
	var list struct {
		Items []struct {
			Key      string `json:"key"`
			UploadID string `json:"uploadId"`
			Parts    int    `json:"parts"`
			Size     int64  `json:"size"`
		} `json:"items"`
	}
	if err := v.call(t, "bucket.listUploads", nil, &list); err != nil {
		t.Fatalf("bucket.listUploads: %v", err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("bucket.listUploads() = %+v, want 2 uploads", list.Items)
	}
	for _, u := range list.Items {
		if u.Key == "abandoned/a.bin" && (u.Parts != 2 || u.Size != 10<<20) {
			t.Errorf("bucket.listUploads() a.bin = %+v, want 2 parts of 10 MiB in all", u)
		}
	}
	type abortPlan struct {
		Count int    `json:"count"`
		Parts int    `json:"parts"`
		Size  int64  `json:"size"`
		Plan  string `json:"plan"`
	}
	// The abort takes the plan bucket.planAbortUploads gave for the same filter.
	plan := func(params map[string]any) abortPlan {
		t.Helper()
		var p abortPlan
		if err := v.call(t, "bucket.planAbortUploads", params, &p); err != nil {
			t.Fatalf("bucket.planAbortUploads(%v): %v", params, err)
		}
		return p
	}
	abort := func(key, uploadID string) map[string]any {
		params := map[string]any{"uploads": []map[string]string{{"key": key, "uploadId": uploadID}}}
		params["plan"] = plan(params).Plan
		return params
	}
	var res struct {
		Aborted     int `json:"aborted"`
		AlreadyGone int `json:"alreadyGone"`
	}
	pa := plan(map[string]any{"uploads": []map[string]string{{"key": "abandoned/a.bin", "uploadId": a}}})
	if pa.Count != 1 || pa.Parts != 2 || pa.Size != 10<<20 {
		t.Errorf("bucket.planAbortUploads(a.bin) = %+v, want 1 upload of 2 parts, 10 MiB", pa)
	}
	// Without the plan of what it would abort now, nothing is aborted.
	expectDetail(t, "bucket.abortUploads(no plan)",
		v.call(t, "bucket.abortUploads", map[string]any{"olderThanDays": 1}, nil), rpc.KindConflict, "abortPlanChanged")
	other := abort("abandoned/a.bin", a)
	other["uploads"] = []map[string]string{{"key": "abandoned/b.bin", "uploadId": "x"}}
	expectDetail(t, "bucket.abortUploads(plan of another set)",
		v.call(t, "bucket.abortUploads", other, nil), rpc.KindConflict, "abortPlanChanged")
	if err := v.call(t, "bucket.abortUploads", abort("abandoned/a.bin", a), &res); err != nil {
		t.Fatalf("bucket.abortUploads(a.bin): %v", err)
	}
	if res.Aborted != 1 {
		t.Fatalf("bucket.abortUploads(a.bin) aborted %d, want 1", res.Aborted)
	}
	list.Items = nil
	if err := v.call(t, "bucket.listUploads", nil, &list); err != nil {
		t.Fatalf("bucket.listUploads after abort: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].Key != "abandoned/b.bin" {
		t.Fatalf("bucket.listUploads() after abort = %+v, want only abandoned/b.bin", list.Items)
	}
	// "older than N days" keeps today's uploads
	if p := plan(map[string]any{"olderThanDays": 1}); p.Count != 0 {
		t.Errorf("bucket.planAbortUploads(olderThanDays 1) = %+v, want none", p)
	}
	old := map[string]any{"olderThanDays": 1}
	old["plan"] = plan(old).Plan
	if err := v.call(t, "bucket.abortUploads", old, &res); err != nil {
		t.Fatalf("bucket.abortUploads(olderThanDays 1): %v", err)
	}
	if res.Aborted != 0 {
		t.Errorf("bucket.abortUploads(olderThanDays 1) aborted %d, want 0", res.Aborted)
	}
	expectKind(t, "bucket.abortUploads(no uploads)", v.call(t, "bucket.abortUploads", nil, nil), rpc.KindInvalidParams)
	err := v.call(t, "bucket.abortUploads", abort(list.Items[0].Key, list.Items[0].UploadID), &res)
	if err != nil {
		t.Fatalf("bucket.abortUploads(b.bin): %v", err)
	}
	if res.Aborted != 1 {
		t.Fatalf("bucket.abortUploads(b.bin) aborted %d, want 1", res.Aborted)
	}
	list.Items = nil
	if err := v.call(t, "bucket.listUploads", nil, &list); err != nil {
		t.Fatalf("bucket.listUploads after aborting all: %v", err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("bucket.listUploads() after aborting all = %+v, want none", list.Items)
	}
}

func TestBucket_ScopedUser(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Users["scoped"])
	own := NewBucket(t, e.Client(e.Root), BucketOptions{})
	var bl bucketList
	if err := b.Call(Ctx(t), "bucket.list", map[string]string{"connectionId": conn}, &bl); err != nil {
		t.Fatalf("bucket.list as the scoped user: %v", err)
	}
	if len(bl.Items) < 4 {
		t.Fatalf("bucket.list() as the scoped user = %+v, want at least 4 buckets", bl.Items)
	}
	// its own bucket works, others are denied per call — nothing else breaks
	if err := b.Call(Ctx(t), "object.list", map[string]any{"connectionId": conn, "bucket": own}, nil); err != nil {
		t.Fatalf("object.list(own bucket): %v", err)
	}
	foreign := map[string]any{"connectionId": conn, "bucket": "seed-plain"}
	expectKind(t, "object.list(seed-plain)", b.Call(Ctx(t), "object.list", foreign, nil),
		rpc.KindAccessDenied)
	expectKind(t, "bucket.getLifecycle(seed-plain)", b.Call(Ctx(t), "bucket.getLifecycle", foreign, nil),
		rpc.KindAccessDenied)
	var info bucketInfo
	if err := b.Call(Ctx(t), "bucket.info", map[string]any{"connectionId": conn, "bucket": own}, &info); err != nil {
		t.Fatalf("bucket.info(own bucket): %v", err)
	}
	if err := b.Call(Ctx(t), "object.list", map[string]any{"connectionId": conn, "bucket": own}, nil); err != nil {
		t.Fatalf("object.list(own bucket) after denials: %v", err)
	}
}
