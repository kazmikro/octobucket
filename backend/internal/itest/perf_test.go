//go:build integration

package itest

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// TestPerf_Baseline times what the refactorings of the transfers and the
// listing must not slow down: an upload and a download of 256 MiB and a
// listing of 5000 keys through the backend, three runs each. It is slow and
// only runs with OCTO_PERF set; the times are logged (go test -v).
func TestPerf_Baseline(t *testing.T) {
	if os.Getenv("OCTO_PERF") == "" {
		t.Skip("set OCTO_PERF=1 to time transfers and listings")
	}
	const (
		size = 256 << 20
		keys = 5000
		runs = 3
	)
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	parallel(t, keys, func(i int) error {
		_, err := fx.root.PutObject(Ctx(t), &s3.PutObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(fmt.Sprintf("list/%05d", i)),
			Body: strings.NewReader("x"),
		})
		return err
	})
	src, _ := randomFile(t, t.TempDir(), "big.bin", size)
	for run := range runs {
		key := fmt.Sprintf("perf/%d/big.bin", run)
		start := time.Now()
		if up := b.upload(t, conn, bucket, key, src); up.State != "done" {
			t.Fatalf("transfer.upload(%s) = %+v, want done", key, up)
		}
		upload := time.Since(start)

		start = time.Now()
		var tr Transfer
		params := downloadInto(t, map[string]any{"connectionId": conn, "bucket": bucket, "key": key})
		if err := b.Call(Ctx(t), "transfer.download", params, &tr); err != nil {
			t.Fatalf("transfer.download(%s): %v", key, err)
		}
		if dn := b.WaitTransfer(t, tr.ID, time.Minute); dn.State != "done" {
			t.Fatalf("transfer.download(%s) = %+v, want done", key, dn)
		}
		download := time.Since(start)

		start = time.Now()
		listed, token := 0, ""
		for {
			var p listPage
			err := b.Call(Ctx(t), "object.list", map[string]any{
				"connectionId": conn, "bucket": bucket, "prefix": "list/", "pageToken": token,
			}, &p)
			if err != nil {
				t.Fatalf("object.list(list/): %v", err)
			}
			listed += len(p.Objects)
			if token = p.NextToken; token == "" {
				break
			}
		}
		listing := time.Since(start)
		if listed != keys {
			t.Fatalf("object.list(list/) = %d keys, want %d", listed, keys)
		}
		t.Logf("run %d: upload 256 MiB %v (%.0f MiB/s), download %v (%.0f MiB/s), list %d keys %v",
			run+1, upload.Round(time.Millisecond), float64(size>>20)/upload.Seconds(),
			download.Round(time.Millisecond), float64(size>>20)/download.Seconds(),
			keys, listing.Round(time.Millisecond))
	}
}
