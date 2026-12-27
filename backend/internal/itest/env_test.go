//go:build integration

package itest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func errCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	return ""
}

// Case 0.5: the seeded environment matches what later stages rely on.
func TestEnv_SeedBuckets(t *testing.T) {
	e := LoadEnv(t)
	c := e.Client(e.Root)
	out, err := c.ListBuckets(Ctx(t), &s3.ListBucketsInput{})
	if err != nil {
		t.Fatalf("ListBuckets: %v", err)
	}
	have := make(map[string]bool, len(out.Buckets))
	for _, b := range out.Buckets {
		have[aws.ToString(b.Name)] = true
	}
	for _, want := range []string{"seed-plain", "seed-versioned", "seed-locked"} {
		if !have[want] {
			t.Errorf("ListBuckets() has no %s, want the seed buckets", want)
		}
	}
}

func TestEnv_SeedPagination2500(t *testing.T) {
	e := LoadEnv(t)
	c := e.Client(e.Root)
	p := s3.NewListObjectsV2Paginator(c, &s3.ListObjectsV2Input{
		Bucket: aws.String("seed-plain"), Prefix: aws.String("many/"), MaxKeys: aws.Int32(1000),
	})
	pages, keys := 0, make(map[string]bool, 2500)
	for p.HasMorePages() {
		page, err := p.NextPage(Ctx(t))
		if err != nil {
			t.Fatalf("ListObjectsV2(seed-plain/many/) page %d: %v", pages+1, err)
		}
		pages++
		for _, o := range page.Contents {
			if keys[*o.Key] {
				t.Fatalf("ListObjectsV2(seed-plain/many/) returned %s twice", *o.Key)
			}
			keys[*o.Key] = true
		}
	}
	if len(keys) != 2500 || pages != 3 {
		t.Fatalf("ListObjectsV2(seed-plain/many/) = %d keys in %d pages, want 2500 in 3",
			len(keys), pages)
	}
}

func TestEnv_SeedEdgeObjects(t *testing.T) {
	e := LoadEnv(t)
	c := e.Client(e.Root)
	ctx := Ctx(t)

	out, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("seed-plain"), Prefix: aws.String("weird/")})
	if err != nil {
		t.Fatalf("ListObjectsV2(seed-plain/weird/): %v", err)
	}
	var got []string
	for _, o := range out.Contents {
		got = append(got, strings.TrimPrefix(*o.Key, "weird/"))
	}
	sort.Strings(got)
	want := []string{"a+b=c&d.txt", "emoji-🐧.txt", "percent%20literal.txt", "quote'and\"dq.txt", "пробел и кириллица.txt"}
	sort.Strings(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ListObjectsV2(seed-plain/weird/) keys mismatch (-want +got):\n%s", diff)
	}

	tests := []struct {
		giveKey  string
		wantSize int64
	}{
		{"empty.bin", 0},
		{"folder/", 0},
		{"big/64mb.bin", 64 << 20},
	}
	for _, tt := range tests {
		t.Run(tt.giveKey, func(t *testing.T) {
			h, err := c.HeadObject(ctx, &s3.HeadObjectInput{
				Bucket: aws.String("seed-plain"), Key: aws.String(tt.giveKey),
			})
			if err != nil {
				t.Fatalf("HeadObject(%s): %v", tt.giveKey, err)
			}
			if got := aws.ToInt64(h.ContentLength); got != tt.wantSize {
				t.Errorf("HeadObject(%s) size = %d, want %d", tt.giveKey, got, tt.wantSize)
			}
		})
	}

	root, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("seed-plain"), Delimiter: aws.String("/")})
	if err != nil {
		t.Fatalf("ListObjectsV2(seed-plain, delimiter /): %v", err)
	}
	var prefixes []string
	for _, p := range root.CommonPrefixes {
		prefixes = append(prefixes, *p.Prefix)
	}
	wantPrefixes := []string{"big/", "folder/", "many/", "nested/", "weird/"}
	if diff := cmp.Diff(wantPrefixes, prefixes); diff != "" {
		t.Errorf("ListObjectsV2(seed-plain) prefixes mismatch (-want +got):\n%s", diff)
	}

	obj, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("seed-plain"), Key: aws.String("big/64mb.bin")})
	if err != nil {
		t.Fatalf("GetObject(big/64mb.bin): %v", err)
	}
	h := sha256.New()
	_, err = io.Copy(h, obj.Body)
	obj.Body.Close()
	if err != nil {
		t.Fatalf("read big/64mb.bin: %v", err)
	}
	sum, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("seed-plain"), Key: aws.String("big/64mb.bin.sha256")})
	if err != nil {
		t.Fatalf("GetObject(big/64mb.bin.sha256): %v", err)
	}
	want64, _ := io.ReadAll(sum.Body)
	sum.Body.Close()
	if got := hex.EncodeToString(h.Sum(nil)); got != string(bytes.TrimSpace(want64)) {
		t.Errorf("sha256(big/64mb.bin) = %s, want %s", got, bytes.TrimSpace(want64))
	}
}

func TestEnv_SeedVersioning(t *testing.T) {
	e := LoadEnv(t)
	c := e.Client(e.Root)
	ctx := Ctx(t)
	v, err := c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String("seed-versioned")})
	if err != nil {
		t.Fatalf("GetBucketVersioning(seed-versioned): %v", err)
	}
	if v.Status != types.BucketVersioningStatusEnabled {
		t.Fatalf("GetBucketVersioning(seed-versioned) = %q, want Enabled", v.Status)
	}
	out, err := c.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{
		Bucket: aws.String("seed-versioned"), Prefix: aws.String("config/app.yaml"),
	})
	if err != nil {
		t.Fatalf("ListObjectVersions(config/app.yaml): %v", err)
	}
	if len(out.Versions) != 3 || len(out.DeleteMarkers) != 1 || !aws.ToBool(out.DeleteMarkers[0].IsLatest) {
		t.Fatalf("ListObjectVersions(config/app.yaml) = %d versions, %d markers, "+
			"want 3 versions and 1 latest marker", len(out.Versions), len(out.DeleteMarkers))
	}
}

func TestEnv_SeedObjectLock(t *testing.T) {
	e := LoadEnv(t)
	c := e.Client(e.Root)
	ctx := Ctx(t)
	lc, err := c.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{Bucket: aws.String("seed-locked")})
	if err != nil {
		t.Fatalf("GetObjectLockConfiguration(seed-locked): %v", err)
	}
	cfg := lc.ObjectLockConfiguration
	if cfg.ObjectLockEnabled != types.ObjectLockEnabledEnabled || cfg.Rule == nil ||
		cfg.Rule.DefaultRetention.Mode != types.ObjectLockRetentionModeGovernance {
		t.Errorf("GetObjectLockConfiguration(seed-locked) = %+v, want enabled with default GOVERNANCE",
			cfg)
	}
	r, err := c.GetObjectRetention(ctx, &s3.GetObjectRetentionInput{Bucket: aws.String("seed-locked"), Key: aws.String("locked.txt")})
	if err != nil {
		t.Fatalf("GetObjectRetention(locked.txt): %v", err)
	}
	if r.Retention.Mode != types.ObjectLockRetentionModeGovernance || !r.Retention.RetainUntilDate.After(time.Now()) {
		t.Errorf("GetObjectRetention(locked.txt) = %+v, want GOVERNANCE until a future date",
			r.Retention)
	}
}

func TestEnv_SeedUsers(t *testing.T) {
	e := LoadEnv(t)
	ctx := Ctx(t)
	put := func(c *s3.Client, bucket, key string) error {
		_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader("x")})
		return err
	}

	ro := e.Client(e.Users["readonly"])
	if _, err := ro.ListBuckets(ctx, &s3.ListBucketsInput{}); err != nil {
		t.Errorf("readonly ListBuckets: %v", err)
	}
	if _, err := ro.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("seed-plain"), Key: aws.String("empty.bin")}); err != nil {
		t.Errorf("readonly GetObject(empty.bin): %v", err)
	}
	if err := put(ro, "seed-plain", "should-fail.txt"); errCode(err) != "AccessDenied" {
		t.Errorf("readonly PutObject(seed-plain) = %v, want AccessDenied", err)
	}

	na := e.Client(e.Users["noaccess"])
	if _, err := na.ListBuckets(ctx, &s3.ListBucketsInput{}); errCode(err) != "AccessDenied" {
		t.Errorf("noaccess ListBuckets() = %v, want AccessDenied", err)
	}

	sc := e.Client(e.Users["scoped"])
	if _, err := sc.ListBuckets(ctx, &s3.ListBucketsInput{}); err != nil {
		t.Errorf("scoped ListBuckets: %v", err)
	}
	if _, err := sc.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("seed-plain")}); errCode(err) != "AccessDenied" {
		t.Errorf("scoped ListObjectsV2(seed-plain) = %v, want AccessDenied", err)
	}
	b := NewBucket(t, sc, BucketOptions{})
	if err := put(sc, b, "ok.txt"); err != nil {
		t.Errorf("scoped PutObject(%s/ok.txt): %v", b, err)
	}

	bad := e.Client(User{Key: e.Root.Key, Secret: "wrong-secret"})
	if _, err := bad.ListBuckets(ctx, &s3.ListBucketsInput{}); errCode(err) != "SignatureDoesNotMatch" {
		t.Errorf("ListBuckets() with a wrong secret = %v, want SignatureDoesNotMatch", err)
	}
}

func TestEnv_TLSEndpoint(t *testing.T) {
	e := LoadEnv(t)
	ctx := Ctx(t)
	withCA := e.Client(e.Root, WithEndpoint(e.TLSEndpoint), WithHTTPClient(HTTPClientWithCA(t, e.CACert)))
	if _, err := withCA.ListBuckets(ctx, &s3.ListBucketsInput{}); err != nil {
		t.Fatalf("ListBuckets() over TLS with the CA: %v", err)
	}
	noCA := e.Client(e.Root, WithEndpoint(e.TLSEndpoint))
	_, err := noCA.ListBuckets(ctx, &s3.ListBucketsInput{})
	var certErr *tls.CertificateVerificationError
	if !errors.As(err, &certErr) {
		t.Fatalf("ListBuckets() over TLS without the CA = %v, want a certificate error", err)
	}
}

// The harness removes versioned + governance-locked buckets completely.
func TestEnv_HarnessCleansLockedBucket(t *testing.T) {
	e := LoadEnv(t)
	c := e.Client(e.Root)
	ctx := Ctx(t)
	b := NewBucket(t, c, BucketOptions{ObjectLock: true})
	for i := range 3 {
		_, err := c.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(b), Key: aws.String("k.txt"), Body: strings.NewReader(strings.Repeat("v", i+1)),
			ObjectLockMode:            types.ObjectLockModeGovernance,
			ObjectLockRetainUntilDate: aws.Time(time.Now().Add(24 * time.Hour)),
		})
		if err != nil {
			t.Fatalf("PutObject(k.txt) #%d: %v", i+1, err)
		}
	}
	if _, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(b), Key: aws.String("k.txt")}); err != nil {
		t.Fatalf("DeleteObject(k.txt): %v", err) // creates a delete marker
	}
	if err := RemoveBucket(ctx, c, b); err != nil {
		t.Fatalf("RemoveBucket(%s): %v", b, err)
	}
	if _, err := c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(b)}); err == nil {
		t.Fatalf("HeadBucket(%s) after RemoveBucket = nil error, want the bucket gone", b)
	}
}

// The harness drives a real octod over JSON-RPC.
func TestEnv_BackendOverRPC(t *testing.T) {
	b := StartBackend(t)
	var pong struct {
		Pong bool `json:"pong"`
	}
	if err := b.Call(Ctx(t), "ping", nil, &pong); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if !pong.Pong {
		t.Errorf("ping() = %+v, want pong true", pong)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := b.Call(ctx, "debug.sleep", map[string]int{"ms": 10_000}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("debug.sleep(10s) with a 100ms deadline = %v, want context.DeadlineExceeded", err)
	}
	var rerr *rpc.Error
	if err := b.Call(Ctx(t), "nope", nil, nil); !errors.As(err, &rerr) || rerr.Kind() != rpc.KindMethodNotFound {
		t.Errorf("nope() = %v, want kind %s", err, rpc.KindMethodNotFound)
	}
}
