//go:build integration

package itest

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// app.activity reports a running upload (what quitting would cancel), and
// a shutdown while it runs cancels it and aborts its multipart upload
// before the backend exits.
func TestActivity_ShutdownCancelsAndCleansUp(t *testing.T) {
	fx := newFixture(t, BucketOptions{}, withBackendEnv("OCTOD_DEBUG_TRANSFER_BPS=8388608", "OCTOD_DEBUG_PROGRESS_MS=50"))
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket

	type activity struct {
		Active    bool `json:"active"`
		Uploads   int  `json:"uploads"`
		Downloads int  `json:"downloads"`
		Jobs      []struct {
			Name string `json:"name"`
		} `json:"jobs"`
	}
	var idle activity
	if err := b.Call(Ctx(t), "app.activity", nil, &idle); err != nil {
		t.Fatalf("app.activity: %v", err)
	}
	if idle.Active || idle.Uploads != 0 || idle.Jobs == nil {
		t.Fatalf("app.activity() before uploading = %+v, want nothing active and an empty job list", idle)
	}

	src, _ := randomFile(t, t.TempDir(), "big.bin", 64<<20)
	var res transferList
	upload := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "", "localPath": src}
	if err := b.Call(Ctx(t), "transfer.upload", upload, &res); err != nil {
		t.Fatalf("transfer.upload(big.bin): %v", err)
	}
	b.waitTransferProgress(t, res.Items[0].ID)
	started := waitFor(t, 10*time.Second, func() bool {
		ups, err := root.ListMultipartUploads(Ctx(t), &s3.ListMultipartUploadsInput{Bucket: aws.String(bucket)})
		if err != nil {
			t.Fatalf("ListMultipartUploads(%s): %v", bucket, err)
		}
		return len(ups.Uploads) > 0
	})
	if !started {
		t.Fatal("ListMultipartUploads() during transfer.upload = none within 10s, want one")
	}
	var busy activity
	if err := b.Call(Ctx(t), "app.activity", nil, &busy); err != nil {
		t.Fatalf("app.activity: %v", err)
	}
	if !busy.Active || busy.Uploads != 1 {
		t.Fatalf("app.activity() during the upload = %+v, want one upload", busy)
	}

	start := time.Now()
	if err := b.Call(Ctx(t), "shutdown", nil, nil); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case <-b.exited:
	case <-time.After(30 * time.Second):
		t.Fatal("octod still running 30s after shutdown")
	}
	t.Logf("octod exited %v after shutdown", time.Since(start))
	ups, err := root.ListMultipartUploads(Ctx(t), &s3.ListMultipartUploadsInput{Bucket: aws.String(bucket)})
	if err != nil {
		t.Fatalf("ListMultipartUploads(%s): %v", bucket, err)
	}
	if len(ups.Uploads) != 0 {
		t.Errorf("ListMultipartUploads() after shutdown = %d uploads, want 0: the shutdown aborts them", len(ups.Uploads))
	}
}
