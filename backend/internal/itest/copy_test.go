//go:build integration

package itest

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3x"
)

func copyParams(conn, bucket, prefix string, keys, prefixes []string, destBucket, destPrefix, mode string) map[string]any {
	return map[string]any{
		"connectionId": conn, "bucket": bucket, "prefix": prefix, "keys": keys, "prefixes": prefixes,
		"destBucket": destBucket, "destPrefix": destPrefix, "mode": mode,
	}
}

func getBody(t *testing.T, c *s3.Client, bucket, key string) string {
	t.Helper()
	out, err := c.GetObject(Ctx(t), &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		t.Fatalf("GetObject(%s/%s): %v", bucket, key, err)
	}
	defer out.Body.Close()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatalf("ReadAll(%s/%s): %v", bucket, key, err)
	}
	return string(data)
}

func TestCopy_WithinAndAcrossBuckets(t *testing.T) {
	const copyLimit = 5 << 20
	v := newFixture(t, BucketOptions{}, withBackendEnv(fmt.Sprintf("OCTOD_DEBUG_COPY_LIMIT=%d", copyLimit)))
	big := bytes.Repeat([]byte("0123456789"), (copyLimit+1<<20)/10)
	_, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(v.bucket), Key: aws.String("dir/sub/big.bin"), Body: bytes.NewReader(big),
		ContentType: aws.String("application/x-test"), Metadata: map[string]string{"owner": "qa"},
		Tagging: aws.String("team=ops"),
	})
	if err != nil {
		t.Fatalf("PutObject(dir/sub/big.bin): %v", err)
	}
	v.put(t, "dir/a.txt", "a")
	v.put(t, "dir/sub/", "")
	v.put(t, "dir/sub/deep/b.txt", "b")
	v.put(t, "dir/other.txt", "not selected")
	other := NewBucket(t, v.root, BucketOptions{})

	sel := func(destBucket, destPrefix string) map[string]any {
		return copyParams(v.conn, v.bucket, "dir/", []string{"dir/a.txt"}, []string{"dir/sub/"},
			destBucket, destPrefix, "copy")
	}
	c := v.b.copyDone(t, sel(v.bucket, "out"), "")
	if c.State != "done" || c.Total != 4 || c.Copied != 4 || c.Failed != 0 ||
		c.Bytes != int64(len(big))+2 {
		t.Fatalf("copy.start(within the bucket) = %+v, want done with 4 copied, %d bytes",
			c, len(big)+2)
	}
	c = v.b.copyDone(t, sel(other, ""), "")
	if c.State != "done" || c.Copied != 4 {
		t.Fatalf("copy.start(to another bucket) = %+v, want done with 4 copied", c)
	}

	wantKeys := map[string][]string{
		v.bucket: {"dir/a.txt", "dir/other.txt", "dir/sub/", "dir/sub/big.bin", "dir/sub/deep/b.txt",
			"out/a.txt", "out/sub/", "out/sub/big.bin", "out/sub/deep/b.txt"},
		other: {"a.txt", "sub/", "sub/big.bin", "sub/deep/b.txt"},
	}
	for bucket, want := range wantKeys {
		if diff := cmp.Diff(want, listKeys(t, v.root, bucket, "")); diff != "" {
			t.Errorf("keys of %s mismatch (-want +got):\n%s", bucket, diff)
		}
	}
	for _, ref := range []s3x.ObjectRef{{Bucket: v.bucket, Key: "out/sub/big.bin"}, {Bucket: other, Key: "sub/big.bin"}} {
		h, err := v.root.HeadObject(Ctx(t), &s3.HeadObjectInput{Bucket: aws.String(ref.Bucket), Key: aws.String(ref.Key)})
		if err != nil {
			t.Fatalf("HeadObject(%s/%s): %v", ref.Bucket, ref.Key, err)
		}
		if aws.ToInt64(h.ContentLength) != int64(len(big)) || aws.ToString(h.ContentType) != "application/x-test" ||
			h.Metadata["owner"] != "qa" || !strings.Contains(aws.ToString(h.ETag), "-") {
			t.Errorf("HeadObject(%s/%s) = %+v, want a multipart ETag, the size, content type "+
				"and metadata of the source", ref.Bucket, ref.Key, h)
		}
		tags, err := v.root.GetObjectTagging(Ctx(t), &s3.GetObjectTaggingInput{Bucket: aws.String(ref.Bucket), Key: aws.String(ref.Key)})
		if err != nil {
			t.Errorf("GetObjectTagging(%s/%s): %v", ref.Bucket, ref.Key, err)
			continue
		}
		if len(tags.TagSet) != 1 || aws.ToString(tags.TagSet[0].Value) != "ops" {
			t.Errorf("GetObjectTagging(%s/%s) = %+v, want team=ops", ref.Bucket, ref.Key, tags.TagSet)
		}
	}
	if got := getBody(t, v.root, other, "sub/deep/b.txt"); got != "b" {
		t.Errorf("GetObject(%s/sub/deep/b.txt) = %q, want %q", other, got, "b")
	}
}

func TestCopy_Conflicts(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	v.put(t, "dir/a.txt", "new a")
	v.put(t, "dir/b.txt", "new b")
	v.put(t, "out/a.txt", "old a")
	params := copyParams(v.conn, v.bucket, "dir/", []string{"dir/a.txt", "dir/b.txt"}, nil, v.bucket, "out/", "copy")

	res, err := v.b.startCopy(t, params, "")
	if err != nil {
		t.Fatalf("copy.start: %v", err)
	}
	if res.Copy != nil || !slices.Equal(res.Conflicts, []string{"out/a.txt"}) {
		t.Fatalf("copy.start() = %+v, want no copy and conflicts [out/a.txt]", res)
	}
	if keys := listKeys(t, v.root, v.bucket, ""); slices.Contains(keys, "out/b.txt") {
		t.Fatal("copy.start() without onConflict copied out/b.txt, want nothing copied")
	}

	c := v.b.copyDone(t, params, "skip")
	if c.Copied != 1 || c.Skipped != 1 {
		t.Errorf("copy.start(skip) = %+v, want 1 copied and 1 skipped", c)
	}
	if got := getBody(t, v.root, v.bucket, "out/a.txt"); got != "old a" {
		t.Errorf("out/a.txt after skip = %q, want %q", got, "old a")
	}
	c = v.b.copyDone(t, params, "replace")
	if c.Copied != 2 || c.Skipped != 0 {
		t.Errorf("copy.start(replace) = %+v, want 2 copied and none skipped", c)
	}
	if got := getBody(t, v.root, v.bucket, "out/a.txt"); got != "new a" {
		t.Errorf("out/a.txt after replace = %q, want %q", got, "new a")
	}
}

// A move out of an unversioned bucket copies and removes each source on the
// condition that it is still the object copied (RustFS honors If-Match on
// DeleteObject).
func TestCopy_MoveRemovesSources(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	v.put(t, "dir/a.txt", "a")
	v.put(t, "dir/sub/b.txt", "b")
	c := v.b.copyDone(t, copyParams(v.conn, v.bucket, "dir/", []string{"dir/a.txt"},
		[]string{"dir/sub/"}, v.bucket, "moved/", "move"), "")
	if c.State != "done" || c.Copied != 2 || c.Deleted != 2 || c.Failed != 0 {
		t.Errorf("copy.start(move) = %+v, want done with 2 copied and 2 deleted", c)
	}
	want := []string{"moved/a.txt", "moved/sub/b.txt"}
	if diff := cmp.Diff(want, listKeys(t, v.root, v.bucket, "")); diff != "" {
		t.Errorf("keys after the move mismatch (-want +got):\n%s", diff)
	}
	if got := getBody(t, v.root, v.bucket, "moved/sub/b.txt"); got != "b" {
		t.Errorf("moved/sub/b.txt = %q, want %q", got, "b")
	}
}

func TestCopy_MovePreservesVersionedSources(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	v.put(t, "dir/a.txt", "a")
	v.put(t, "dir/sub/b.txt", "b")
	_, err := v.b.startCopy(t, copyParams(v.conn, v.bucket, "dir/", []string{"dir/a.txt"},
		[]string{"dir/sub/"}, v.bucket, "moved/", "move"), "")
	expectDetail(t, "copy.start from a versioned bucket", err, rpc.KindValidation, "copyMoveVersioned")
	want := []string{"dir/a.txt", "dir/sub/b.txt"}
	if diff := cmp.Diff(want, listKeys(t, v.root, v.bucket, "")); diff != "" {
		t.Errorf("bucket contents changed: %s", diff)
	}
	gone, _ := v.deletedAll(t, "dir/", 0)
	if len(gone) != 0 {
		t.Errorf("unexpected delete markers: %v", gone)
	}
}

func TestCopy_ChecksWithoutRequests(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	tests := []struct {
		name       string
		giveParams map[string]any
		wantReason string
	}{
		{"into itself", copyParams(v.conn, v.bucket, "", nil, []string{"a/"}, v.bucket, "a/b", "copy"), "copyIntoItself"},
		// RustFS deletes on condition: a move out of an unversioned bucket is fine.
		{"move", copyParams(v.conn, v.bucket, "", nil, []string{"a/"}, v.bucket, "ab/", "move"), ""},
		{"same folder", copyParams(v.conn, v.bucket, "a/", []string{"a/x"}, nil, v.bucket, "a/", "copy"), "copySameFolder"},
		{"nothing", copyParams(v.conn, v.bucket, "a/", nil, nil, v.bucket, "b/", "copy"), "copyNothing"},
		{"fine", copyParams(v.conn, v.bucket, "", nil, []string{"a/"}, v.bucket, "ab/", "copy"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p problem
			if err := v.b.Call(Ctx(t), "copy.check", tt.giveParams, &p); err != nil {
				t.Fatalf("copy.check: %v", err)
			}
			if p.Reason != tt.wantReason {
				t.Errorf("copy.check() reason = %q, want %q", p.Reason, tt.wantReason)
			}
			if tt.wantReason == "" {
				return
			}
			_, err := v.b.startCopy(t, tt.giveParams, "replace")
			expectDetail(t, "copy.start", err, rpc.KindValidation, tt.wantReason)
		})
	}
}

// A canceled copy stops early and preserves every source.
func TestCopy_Cancel(t *testing.T) {
	const n = 400
	// Slow enough that the cancel below always lands before the move ends.
	v := newFixture(t, BucketOptions{}, withBackendEnv("OCTOD_DEBUG_COPY_DELAY_MS=20"))
	parallel(t, n, func(i int) error {
		_, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{
			Bucket: aws.String(v.bucket), Key: aws.String(fmt.Sprintf("src/%04d", i)),
			Body: strings.NewReader("x"),
		})
		return err
	})

	res, err := v.b.startCopy(t, copyParams(v.conn, v.bucket, "", nil, []string{"src/"}, v.bucket, "dst/", "copy"), "")
	if err != nil {
		t.Fatalf("copy.start(move): %v", err)
	}
	if err := v.b.Call(Ctx(t), "copy.cancel", map[string]any{"id": res.Copy.ID}, nil); err != nil {
		t.Fatalf("copy.cancel: %v", err)
	}
	c := v.b.waitCopy(t, res.Copy.ID, time.Minute)
	if c.State != "canceled" || c.Copied >= n || c.Deleted != 0 {
		t.Fatalf("canceled copy = %+v", c)
	}
	if got := len(listKeys(t, v.root, v.bucket, "src/")); got != n {
		t.Fatalf("source count %d, want %d", got, n)
	}
}

// A move does not delete a source under retention: in a bucket with Object
// Lock that would only hide it behind a delete marker.
func TestCopy_MoveKeepsLockedSources(t *testing.T) {
	v := newFixture(t, BucketOptions{ObjectLock: true})
	_, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(v.bucket), Key: aws.String("dir/locked.txt"), Body: strings.NewReader("l"),
		ObjectLockMode:            types.ObjectLockModeGovernance,
		ObjectLockRetainUntilDate: aws.Time(time.Now().Add(time.Hour)),
	})
	if err != nil {
		t.Fatalf("PutObject(dir/locked.txt): %v", err)
	}
	v.put(t, "dir/free.txt", "f")
	_, err = v.b.startCopy(t, copyParams(v.conn, v.bucket, "dir/", []string{"dir/locked.txt", "dir/free.txt"},
		nil, v.bucket, "out/", "move"), "")
	// Object Lock keeps versioning on: no move before any lock is looked at.
	expectDetail(t, "copy.start from a locked bucket", err, rpc.KindValidation, "copyMoveVersioned")
	want := []string{"dir/free.txt", "dir/locked.txt"}
	if diff := cmp.Diff(want, listKeys(t, v.root, v.bucket, "")); diff != "" {
		t.Errorf("keys after the move mismatch (-want +got):\n%s", diff)
	}
}

// Copies of SSE-C objects: read with the source bucket's key, written with
// the destination bucket's key, or, without one, with the key they
// were read with (which the destination then remembers). A plain object of
// a keyed bucket is read without the key.
func TestCopy_CustomerKeys(t *testing.T) {
	const copyLimit = 5 << 20
	for _, size := range []int{1 << 10, copyLimit + 1<<20} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			v := newVaultEnv(t, BucketOptions{}, fmt.Sprintf("OCTOD_DEBUG_COPY_LIMIT=%d", copyLimit))
			data := randomBytes(size)
			v.ssec.upload(t, v.bucket, "dir/plain.txt", []byte("plain"), s3x.Access{})
			v.setDefault(t, v.bucket, v.keyID)
			v.ssec.upload(t, v.bucket, "dir/secret.bin", data, v.access(t))
			kept := NewBucket(t, v.ssec.client, BucketOptions{})
			keyed := NewBucket(t, v.ssec.client, BucketOptions{})
			otherRaw := randomBytes(s3x.CustomerKeySize)
			otherID := v.b.importKey(t, "other", otherRaw)
			otherKey, _ := s3x.NewCustomerKey(otherRaw)
			v.setDefault(t, keyed, otherID)

			for _, dest := range []string{kept, keyed} {
				c := v.b.copyDone(t, copyParams(v.connID, v.bucket, "dir/",
					[]string{"dir/plain.txt", "dir/secret.bin"}, nil, dest, "", "copy"), "")
				if c.Copied != 2 || c.Failed != 0 {
					t.Fatalf("copy.start(to %s) = %+v, want 2 copied and none failed", dest, c)
				}
				if got, err := v.downloadFrom(t, dest, "secret.bin"); err != nil {
					t.Errorf("transfer.download(%s/secret.bin): %v", dest, err)
				} else if got != string(data) {
					t.Errorf("transfer.download(%s/secret.bin) returned other content", dest)
				}
				if got, err := v.downloadFrom(t, dest, "plain.txt"); err != nil {
					t.Errorf("transfer.download(%s/plain.txt): %v", dest, err)
				} else if got != "plain" {
					t.Errorf("transfer.download(%s/plain.txt) = %q, want %q", dest, got, "plain")
				}
			}
			// A bucket with a key gets no plain object by omission.
			plain := func(bucket string) error {
				_, err := s3x.Head(Ctx(t), v.ssec.client, s3x.ObjectRef{Bucket: bucket, Key: "plain.txt"}, s3x.Access{})
				return err
			}
			if err := plain(kept); err != nil {
				t.Errorf("s3x.Head(%s/plain.txt) without a key: %v, want it plain", kept, err)
			}
			expectKind(t, "s3x.Head(keyed plain.txt) without a key", plain(keyed),
				rpc.KindKeyRequired)
			secret := func(bucket string) s3x.ObjectRef { return s3x.ObjectRef{Bucket: bucket, Key: "secret.bin"} }
			if _, err := s3x.Head(Ctx(t), v.ssec.client, secret(kept), v.access(t)); err != nil {
				t.Errorf("s3x.Head(%s/secret.bin) with the source key: %v", kept, err)
			}
			_, err := s3x.Head(Ctx(t), v.ssec.client, secret(keyed), v.access(t))
			expectKind(t, "s3x.Head(keyed secret.bin) with the source key", err,
				rpc.KindKeyMismatch)
			if _, err := s3x.Head(Ctx(t), v.ssec.client, secret(keyed), s3x.Access{Key: &otherKey}); err != nil {
				t.Errorf("s3x.Head(%s/secret.bin) with the write key of the bucket: %v", keyed, err)
			}
		})
	}
}
