//go:build integration

package itest

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestVersion_DeleteSpecificVersions(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	delVersion := func(key, id string) error {
		return v.b.Call(Ctx(t), "object.deleteVersion",
			map[string]any{"connectionId": v.conn, "bucket": v.bucket, "key": key, "versionId": id}, nil)
	}
	v1 := v.put(t, "f", "1")
	v2 := v.put(t, "f", "2")
	v3 := v.put(t, "f", "3")

	// non-current: current unchanged
	if err := delVersion("f", v2); err != nil {
		t.Fatalf("object.deleteVersion(f, v2): %v", err)
	}
	if body := v.mustGet(t, "f"); body != "3" {
		t.Fatalf("f after deleting a noncurrent version = %q, want %q", body, "3")
	}
	// current: the previous one becomes current
	if err := delVersion("f", v3); err != nil {
		t.Fatalf("object.deleteVersion(f, v3): %v", err)
	}
	if body := v.mustGet(t, "f"); body != "1" {
		t.Fatalf("f after deleting the current version = %q, want %q", body, "1")
	}
	// only remaining version: object disappears without a delete marker
	if err := delVersion("f", v1); err != nil {
		t.Fatalf("object.deleteVersion(f, v1): %v", err)
	}
	if h := v.history(t, "f"); len(h) != 0 {
		t.Errorf("object.listVersions(f) after deleting every version = %+v, want none", h)
	}
	if d, _ := v.deletedAll(t, "", 0); len(d) != 0 {
		t.Errorf("object.listDeleted() = %+v, want none", d)
	}
	// deleting a delete marker version = restore
	v.put(t, "g", "g")
	v.del(t, "g")
	h := v.history(t, "g")
	if err := delVersion("g", h[0].VersionID); err != nil {
		t.Fatalf("object.deleteVersion(g, delete marker): %v", err)
	}
	if body := v.mustGet(t, "g"); body != "g" {
		t.Errorf("g after deleting its delete marker = %q, want %q", body, "g")
	}
	expectKind(t, "object.deleteVersion(f, no-such-version-id)", delVersion("f", "no-such-version-id"),
		rpc.KindValidation) // malformed id
}

func TestVersion_Promote(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	_, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{Bucket: aws.String(v.bucket), Key: aws.String("dir/a b+c.txt"),
		Body: strings.NewReader("old"), ContentType: aws.String("text/x-old"), Metadata: map[string]string{"origin": "v1"}})
	if err != nil {
		t.Fatalf("PutObject(dir/a b+c.txt): %v", err)
	}
	old := v.history(t, "dir/a b+c.txt")[0].VersionID
	v.put(t, "dir/a b+c.txt", "new")

	promote := func(versionID string) map[string]any {
		return map[string]any{
			"connectionId": v.conn, "bucket": v.bucket, "key": "dir/a b+c.txt", "versionId": versionID,
		}
	}
	var res struct {
		VersionID string `json:"versionId"`
	}
	if err := v.b.Call(Ctx(t), "object.promoteVersion", promote(old), &res); err != nil {
		t.Fatalf("object.promoteVersion(%s): %v", old, err)
	}
	if body := v.mustGet(t, "dir/a b+c.txt"); body != "old" {
		t.Errorf("dir/a b+c.txt after object.promoteVersion = %q, want %q", body, "old")
	}
	h := v.history(t, "dir/a b+c.txt")
	if len(h) != 3 || h[0].VersionID != res.VersionID || h[2].VersionID != old {
		t.Errorf("object.listVersions(dir/a b+c.txt) = %+v, want 3: new %s on top, %s at the bottom",
			h, res.VersionID, old)
	}
	hd, err := v.root.HeadObject(Ctx(t),
		&s3.HeadObjectInput{Bucket: aws.String(v.bucket), Key: aws.String("dir/a b+c.txt")})
	if err != nil {
		t.Fatalf("HeadObject(dir/a b+c.txt): %v", err)
	}
	if aws.ToString(hd.ContentType) != "text/x-old" || hd.Metadata["origin"] != "v1" {
		t.Errorf("HeadObject(dir/a b+c.txt) = type %q, metadata %v, want text/x-old and origin v1",
			aws.ToString(hd.ContentType), hd.Metadata)
	}
	// a delete marker cannot be promoted
	v.del(t, "dir/a b+c.txt")
	marker := v.history(t, "dir/a b+c.txt")[0].VersionID
	expectKind(t, "object.promoteVersion(delete marker)",
		v.b.Call(Ctx(t), "object.promoteVersion", promote(marker), nil), rpc.KindValidation)
}

// Large versions are copied in parts (threshold lowered for the test).
func TestVersion_PromoteMultipart(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true}, withBackendEnv("OCTOD_DEBUG_COPY_LIMIT=5242880"))
	big := bytes.Repeat([]byte("0123456789abcdef"), 13<<16) // 13 MiB → 3 parts of 5 MiB
	_, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{Bucket: aws.String(v.bucket), Key: aws.String("big.bin"),
		Body: bytes.NewReader(big), ContentType: aws.String("application/x-test")})
	if err != nil {
		t.Fatalf("PutObject(big.bin): %v", err)
	}
	old := v.history(t, "big.bin")[0].VersionID
	v.put(t, "big.bin", "small now")
	promote := map[string]any{"connectionId": v.conn, "bucket": v.bucket, "key": "big.bin", "versionId": old}
	if err := v.b.Call(Ctx(t), "object.promoteVersion", promote, nil); err != nil {
		t.Fatalf("object.promoteVersion(%s): %v", old, err)
	}
	body := v.mustGet(t, "big.bin")
	if body != string(big) {
		t.Errorf("big.bin after object.promoteVersion = %d bytes not matching, want the %d bytes of %s",
			len(body), len(big), old)
	}
	hd, err := v.root.HeadObject(Ctx(t), &s3.HeadObjectInput{Bucket: aws.String(v.bucket), Key: aws.String("big.bin")})
	if err != nil {
		t.Fatalf("HeadObject(big.bin): %v", err)
	}
	if !strings.HasSuffix(aws.ToString(hd.ETag), `-3"`) || aws.ToString(hd.ContentType) != "application/x-test" {
		t.Errorf("HeadObject(big.bin) = ETag %s, type %s, want a 3-part ETag and application/x-test",
			aws.ToString(hd.ETag), aws.ToString(hd.ContentType))
	}
	ups, err := v.root.ListMultipartUploads(Ctx(t), &s3.ListMultipartUploadsInput{Bucket: aws.String(v.bucket)})
	if err != nil {
		t.Fatalf("ListMultipartUploads(%s): %v", v.bucket, err)
	}
	if len(ups.Uploads) != 0 {
		t.Errorf("ListMultipartUploads(%s) = %d uploads, want none", v.bucket, len(ups.Uploads))
	}
}

// Making an old version current keeps its content headers, metadata and tags,
// also when the version is copied in parts.
func TestVersion_PromoteKeepsAttributes(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true}, withBackendEnv("OCTOD_DEBUG_COPY_LIMIT=5242880"))
	tests := []struct {
		giveName string
		giveSize int
	}{
		{"small.bin", 1 << 10},  // CopyObject
		{"large.bin", 11 << 20}, // multipart copy
	}
	for _, tt := range tests {
		t.Run(tt.giveName, func(t *testing.T) {
			_, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{Bucket: aws.String(v.bucket), Key: aws.String(tt.giveName),
				Body:        bytes.NewReader(bytes.Repeat([]byte("x"), tt.giveSize)),
				ContentType: aws.String("application/x-test"), CacheControl: aws.String("max-age=60"),
				ContentDisposition: aws.String(`attachment; filename="r.bin"`), ContentLanguage: aws.String("ru"),
				Metadata: map[string]string{"owner": "qa"}, Tagging: aws.String("team=ops&tier=gold")})
			if err != nil {
				t.Fatalf("PutObject(%s): %v", tt.giveName, err)
			}
			old := v.history(t, tt.giveName)[0].VersionID
			v.put(t, tt.giveName, "replaced")
			promote := map[string]any{"connectionId": v.conn, "bucket": v.bucket, "key": tt.giveName, "versionId": old}
			if err := v.b.Call(Ctx(t), "object.promoteVersion", promote, nil); err != nil {
				t.Fatalf("object.promoteVersion(%s): %v", old, err)
			}
			h, err := v.root.HeadObject(Ctx(t), &s3.HeadObjectInput{Bucket: aws.String(v.bucket), Key: aws.String(tt.giveName)})
			if err != nil {
				t.Fatalf("HeadObject(%s): %v", tt.giveName, err)
			}
			if aws.ToInt64(h.ContentLength) != int64(tt.giveSize) || aws.ToString(h.ContentType) != "application/x-test" ||
				aws.ToString(h.CacheControl) != "max-age=60" || aws.ToString(h.ContentDisposition) != `attachment; filename="r.bin"` ||
				aws.ToString(h.ContentLanguage) != "ru" || h.Metadata["owner"] != "qa" {
				t.Errorf("HeadObject(%s) = %+v, want the size, content headers and metadata of %s",
					tt.giveName, h, old)
			}
			tags, err := v.root.GetObjectTagging(Ctx(t), &s3.GetObjectTaggingInput{Bucket: aws.String(v.bucket), Key: aws.String(tt.giveName)})
			if err != nil {
				t.Fatalf("GetObjectTagging(%s): %v", tt.giveName, err)
			}
			got := make(map[string]string, len(tags.TagSet))
			for _, tg := range tags.TagSet {
				got[aws.ToString(tg.Key)] = aws.ToString(tg.Value)
			}
			if diff := cmp.Diff(map[string]string{"team": "ops", "tier": "gold"}, got); diff != "" {
				t.Errorf("GetObjectTagging(%s) mismatch (-want +got):\n%s", tt.giveName, diff)
			}
		})
	}
}

func TestVersion_DownloadSpecificVersion(t *testing.T) {
	v := newFixture(t, BucketOptions{Versioning: true})
	first := v.put(t, "report.csv", "a,b\n1,2\n")
	v.put(t, "report.csv", "a,b\n3,4\n")
	download := func(folder string) map[string]any {
		return map[string]any{
			"connectionId": v.conn, "bucket": v.bucket, "key": "report.csv",
			"versionId": first, "folder": folder,
		}
	}
	var tr Transfer
	if err := v.b.Call(Ctx(t), "transfer.download", download(t.TempDir()), &tr); err != nil {
		t.Fatalf("transfer.download(report.csv, %s): %v", first, err)
	}
	if got := v.b.WaitTransfer(t, tr.ID, time.Minute); got.State != "done" {
		t.Fatalf("transfer.download(report.csv, %s) = %+v, want done", first, got)
	}
	if b, _ := os.ReadFile(tr.LocalPath); string(b) != "a,b\n1,2\n" {
		t.Fatalf("downloaded report.csv = %q, want %q", b, "a,b\n1,2\n")
	}
	// a deleted object's last version is still downloadable by version id
	v.del(t, "report.csv")
	if err := v.b.Call(Ctx(t), "transfer.download", download(t.TempDir()), &tr); err != nil {
		t.Fatalf("transfer.download(deleted report.csv, %s): %v", first, err)
	}
	if got := v.b.WaitTransfer(t, tr.ID, time.Minute); got.State != "done" {
		t.Fatalf("transfer.download(deleted report.csv, %s) = %+v, want done", first, got)
	}
}

func TestVersion_LockedVersion(t *testing.T) {
	v := newFixture(t, BucketOptions{ObjectLock: true})
	_, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(v.bucket), Key: aws.String("wal.bin"), Body: strings.NewReader("x"),
		ObjectLockMode:            types.ObjectLockModeGovernance,
		ObjectLockRetainUntilDate: aws.Time(time.Now().Add(time.Hour)),
	})
	if err != nil {
		t.Fatalf("PutObject(wal.bin): %v", err)
	}
	id := v.history(t, "wal.bin")[0].VersionID
	err = v.b.Call(Ctx(t), "object.deleteVersion",
		map[string]any{"connectionId": v.conn, "bucket": v.bucket, "key": "wal.bin", "versionId": id}, nil)
	expectDetail(t, "object.deleteVersion(wal.bin)", err, rpc.KindLocked, "governanceRetention")
	// seed data: same for the shared locked bucket
	var h versionPage
	err = v.b.Call(Ctx(t), "object.listVersions",
		map[string]any{"connectionId": v.conn, "bucket": "seed-locked", "key": "locked.txt"}, &h)
	if err != nil {
		t.Fatalf("object.listVersions(seed-locked/locked.txt): %v", err)
	}
	if len(h.Versions) == 0 {
		t.Fatalf("object.listVersions(seed-locked/locked.txt) = %v, want versions", h)
	}
	err = v.b.Call(Ctx(t), "object.deleteVersion", map[string]any{
		"connectionId": v.conn, "bucket": "seed-locked", "key": "locked.txt",
		"versionId": h.Versions[0].VersionID,
	}, nil)
	expectKind(t, "object.deleteVersion(seed-locked/locked.txt)", err, rpc.KindLocked)
}
