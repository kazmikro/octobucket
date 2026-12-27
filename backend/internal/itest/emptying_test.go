//go:build integration

package itest

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3x"
)

// While the provider empties a bucket, nothing is written into it: it would
// be deleted a day later. Stopping the emptying allows writes again at once.
func TestLifecycle_EmptyingRefusesWrites(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	other := NewBucket(t, v.root, BucketOptions{})
	if _, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(other), Key: aws.String("x.txt"), Body: strings.NewReader("x"),
	}); err != nil {
		t.Fatalf("PutObject(x.txt): %v", err)
	}
	file, _ := randomFile(t, t.TempDir(), "up.txt", 10)
	upload := func() error {
		params := uploadAs(t, "up.txt", file)
		params["connectionId"], params["bucket"] = v.conn, v.bucket
		return v.b.Call(Ctx(t), "transfer.upload", params, nil)
	}
	copyIn := copyParams(v.conn, other, "", []string{"x.txt"}, nil, v.bucket, "", "copy")
	jobIn := map[string]any{"name": "in", "mode": "copy", "source": local(t.TempDir()),
		"dest": bucketEP(v.conn, v.bucket, "")}

	if err := v.call(t, "bucket.scheduleEmpty", nil, nil); err != nil {
		t.Fatalf("bucket.scheduleEmpty: %v", err)
	}
	today := time.Now().UTC().Format(time.DateOnly)
	if info := v.info(t); info.EmptySince != today || len(info.Unreadable) != 0 {
		t.Fatalf("bucket.info() = %+v, want emptying since %s, everything readable", info, today)
	}

	err := upload()
	expectDetail(t, "transfer.upload", err, rpc.KindConflict, s3x.DetailBucketEmptying)
	if re := (*rpc.Error)(nil); errors.As(err, &re) && re.Data.Params["since"] != today {
		t.Errorf("transfer.upload() params = %v, want since %s", re.Data.Params, today)
	}
	_, err = v.b.startCopy(t, copyIn, "")
	expectDetail(t, "copy.start", err, rpc.KindConflict, s3x.DetailBucketEmptying)
	err = v.call(t, "object.createFolder", map[string]any{"prefix": "", "name": "new"}, nil)
	expectDetail(t, "object.createFolder", err, rpc.KindConflict, s3x.DetailBucketEmptying)
	var check problem
	if err := v.b.Call(Ctx(t), "job.validate", jobIn, &check); err != nil {
		t.Fatalf("job.validate: %v", err)
	}
	if want := (problem{Field: "dest", Reason: s3x.DetailBucketEmptying}); check != want {
		t.Errorf("job.validate() = %+v, want %+v", check, want)
	}
	expectDetail(t, "job.create", v.b.Call(Ctx(t), "job.create", jobIn, nil),
		rpc.KindValidation, s3x.DetailBucketEmptying)
	if keys := listKeys(t, v.root, v.bucket, ""); len(keys) != 0 {
		t.Fatalf("bucket keys after refused writes = %v, want none", keys)
	}

	if err := v.call(t, "bucket.cancelEmpty", nil, nil); err != nil {
		t.Fatalf("bucket.cancelEmpty: %v", err)
	}
	if tr := v.b.upload(t, v.conn, v.bucket, "up.txt", file); tr.State != "done" {
		t.Errorf("transfer.upload() after bucket.cancelEmpty = %+v, want done", tr)
	}
	if c := v.b.copyDone(t, copyIn, ""); c.State != "done" || c.Copied != 1 {
		t.Errorf("copy after bucket.cancelEmpty = %+v, want done with 1 copied", c)
	}
	if err := v.call(t, "object.createFolder", map[string]any{"prefix": "", "name": "new"}, nil); err != nil {
		t.Errorf("object.createFolder after bucket.cancelEmpty: %v", err)
	}
	v.b.createJob(t, "in", "copy", local(t.TempDir()), bucketEP(v.conn, v.bucket, ""), nil)
}

// copy.check tells of the emptying as copy.start does; the emptying cannot
// be scheduled while the application is still copying into the bucket, and
// a disabled emptying rule refuses nothing.
func TestLifecycle_EmptyingAndRunningWrites(t *testing.T) {
	const n = 200
	// Slow enough that the copy is still running when emptying is asked for.
	v := newFixture(t, BucketOptions{}, withBackendEnv("OCTOD_DEBUG_COPY_DELAY_MS=20"))
	other := NewBucket(t, v.root, BucketOptions{})
	parallel(t, n, func(i int) error {
		_, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{
			Bucket: aws.String(other), Key: aws.String(fmt.Sprintf("src/%04d", i)),
			Body: strings.NewReader("x"),
		})
		return err
	})
	copyIn := copyParams(v.conn, other, "", nil, []string{"src/"}, v.bucket, "", "copy")
	res, err := v.b.startCopy(t, copyIn, "")
	if err != nil || res.Copy == nil {
		t.Fatalf("copy.start = %+v, %v", res, err)
	}
	err = v.call(t, "bucket.scheduleEmpty", nil, nil)
	expectDetail(t, "bucket.scheduleEmpty while copying", err, rpc.KindConflict, "bucketWritesActive")
	if re := (*rpc.Error)(nil); errors.As(err, &re) && re.Data.Params["copies"] != float64(1) {
		t.Errorf("bucket.scheduleEmpty params = %v, want one copy", re.Data.Params)
	}
	if err := v.b.Call(Ctx(t), "copy.cancel", map[string]any{"id": res.Copy.ID}, nil); err != nil {
		t.Fatalf("copy.cancel: %v", err)
	}
	v.b.waitCopy(t, res.Copy.ID, time.Minute)

	if err := v.call(t, "bucket.scheduleEmpty", nil, nil); err != nil {
		t.Fatalf("bucket.scheduleEmpty: %v", err)
	}
	var check problem
	if err := v.b.Call(Ctx(t), "copy.check", copyIn, &check); err != nil {
		t.Fatalf("copy.check: %v", err)
	}
	if want := (problem{Field: "destBucket", Reason: s3x.DetailBucketEmptying}); check != want {
		t.Errorf("copy.check into the emptied bucket = %+v, want %+v", check, want)
	}

	var lc struct {
		Revision string           `json:"revision"`
		Rules    []map[string]any `json:"rules"`
	}
	if err := v.call(t, "bucket.getLifecycle", nil, &lc); err != nil {
		t.Fatalf("bucket.getLifecycle: %v", err)
	}
	for _, r := range lc.Rules {
		r["enabled"] = false
	}
	if err := v.call(t, "bucket.putLifecycle",
		map[string]any{"revision": lc.Revision, "rules": lc.Rules}, nil); err != nil {
		t.Fatalf("bucket.putLifecycle(disabled): %v", err)
	}
	if info := v.info(t); info.EmptySince != "" {
		t.Errorf("bucket.info() with the emptying rule disabled = %+v, want no emptying", info)
	}
	check = problem{}
	if err := v.b.Call(Ctx(t), "copy.check", copyIn, &check); err != nil || check.Reason != "" {
		t.Errorf("copy.check with the emptying rule disabled = %+v, %v; want no problem", check, err)
	}
	if err := v.call(t, "bucket.cancelEmpty", nil, nil); err != nil {
		t.Fatalf("bucket.cancelEmpty: %v", err)
	}
	lc.Rules = nil
	if err := v.call(t, "bucket.getLifecycle", nil, &lc); err != nil || len(lc.Rules) != 0 {
		t.Errorf("rules after bucket.cancelEmpty of disabled rules = %+v, %v; want none", lc.Rules, err)
	}
}
