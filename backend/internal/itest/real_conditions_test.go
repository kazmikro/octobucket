//go:build realprovider

package itest

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the SSE-C protocol identifies keys by MD5
	"encoding/base64"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"octobucket/backend/internal/s3x"
)

// TestRealConditionalWrites checks the claims of the provider's
// ConditionalWrites against the server: a write on the condition that the key
// is absent must be refused when it is there. A server that ignores the
// condition overwrites, so a claim it does not keep loses data.
func TestRealConditionalWrites(t *testing.T) {
	r := setupReal(t)
	c, err := realS3Client()
	if err != nil {
		t.Fatalf("realS3Client: %v", err)
	}
	ctx := Ctx(t)
	limits := realQuirks().ConditionalWrites()
	var info bucketInfo
	if err := r.call(t, "bucket.info", nil, &info); err != nil {
		t.Fatalf("bucket.info: %v", err)
	}
	t.Logf("ConditionalWrites claims %+v, bucket versioning %q", limits, info.Versioning)
	if limits.UnversionedOnly && info.Versioning != "" {
		limits.Put, limits.CompleteMultipart = false, false
	}

	writes := []struct {
		name    string
		claimed bool
		write   func(key, body string) error
	}{
		{
			name: "PutObject", claimed: limits.Put,
			write: func(key, body string) error {
				_, err := c.PutObject(ctx, &s3.PutObjectInput{
					Bucket: aws.String(r.bucket), Key: aws.String(key),
					Body: strings.NewReader(body), IfNoneMatch: aws.String("*"),
				})
				return err
			},
		},
		{
			name: "CompleteMultipartUpload", claimed: limits.CompleteMultipart,
			write: func(key, body string) error {
				_, err := realMultipartPut(ctx, c, r.bucket, key, body, nil, aws.String("*"))
				return err
			},
		},
		{
			name: "CopyObject", claimed: limits.CopyHeader != "",
			write: func(key, _ string) error {
				_, err := c.CopyObject(ctx, &s3.CopyObjectInput{
					Bucket: aws.String(r.bucket), Key: aws.String(key),
					CopySource: aws.String(r.bucket + "/" + r.k("conditional/copy-source")),
				}, s3.WithAPIOptions(smithyhttp.SetHeaderValue(limits.CopyHeader, "*")))
				return err
			},
		},
	}
	putPlain(t, c, r.bucket, r.k("conditional/copy-source"), "copy source")
	for _, w := range writes {
		for _, key := range []string{"conditional/" + w.name, "conditional/" + w.name + "-dir/"} {
			t.Run(w.name+"/"+key, func(t *testing.T) {
				if w.name == "CopyObject" && !w.claimed {
					t.Skip("the provider names no condition for CopyObject")
				}
				key := r.k(key)
				if err := w.write(key, "first"); err != nil {
					if w.claimed {
						t.Fatalf("%s to an absent key: %v", w.name, err)
					}
					t.Logf("%s to an absent key (not claimed): %v", w.name, err)
					return
				}
				if w.name == "CopyObject" {
					putPlain(t, c, r.bucket, key, "first")
				}
				err := w.write(key, "second")
				got := getPlain(t, c, r.bucket, key)
				refused := err != nil && httpStatusOf(err) == 412
				t.Logf("%s onto an existing key: status %d, content now %q (claimed %t)",
					w.name, httpStatusOf(err), got, w.claimed)
				if w.claimed && (!refused || got != "first") {
					t.Errorf("%s with If-None-Match onto an existing key = %v, content %q: "+
						"the quirk claims the condition but the server did not keep it", w.name, err, got)
				}
			})
		}
	}
}

// TestRealKeyedETags checks what the confirmation of keyed writes relies on:
// a HEAD with the key answers an ETag IsWrittenETag takes for the write's,
// for a folder marker and for a multipart upload.
func TestRealKeyedETags(t *testing.T) {
	r := setupReal(t)
	if st := r.caps["sseC"]; st == "unsupported" || st == "disabled" {
		t.Skipf("SSE-C is %s here (%s)", st, r.reasons["sseC"])
	}
	c, err := realS3Client()
	if err != nil {
		t.Fatalf("realS3Client: %v", err)
	}
	ctx := Ctx(t)
	raw := randomBytes(32)
	sum := md5.Sum(raw) //nolint:gosec // see the import
	sse := sseC{
		alg: aws.String("AES256"), key: aws.String(base64.StdEncoding.EncodeToString(raw)),
		md5: aws.String(base64.StdEncoding.EncodeToString(sum[:])),
	}
	writes := []struct {
		name  string
		key   string
		write func(key string) (string, error)
	}{
		{name: "folder marker", key: "keyed/dir/", write: func(key string) (string, error) {
			out, err := c.PutObject(ctx, &s3.PutObjectInput{
				Bucket: aws.String(r.bucket), Key: aws.String(key), Body: strings.NewReader(""),
				SSECustomerAlgorithm: sse.alg, SSECustomerKey: sse.key, SSECustomerKeyMD5: sse.md5,
			})
			if err != nil {
				return "", err
			}
			if aws.ToString(out.SSECustomerKeyMD5) != aws.ToString(sse.md5) {
				return "", errStoredWithoutKey
			}
			return aws.ToString(out.ETag), nil
		}},
		{name: "multipart upload", key: "keyed/multipart.bin", write: func(key string) (string, error) {
			return realMultipartPut(ctx, c, r.bucket, key, "multipart body", &sse, nil)
		}},
	}
	for _, w := range writes {
		t.Run(w.name, func(t *testing.T) {
			key := r.k(w.key)
			written, err := w.write(key)
			if errors.Is(err, errStoredWithoutKey) {
				if !realQuirks().StoresEmptyWithoutCustomerKey() {
					t.Fatalf("the provider stored the keyed empty object %s without the key, "+
						"which its quirks do not say", key)
				}
				h, herr := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(r.bucket), Key: aws.String(key)})
				if herr != nil || aws.ToString(h.SSECustomerAlgorithm) != "" {
					t.Fatalf("HEAD %s without a key = %v: neither encrypted nor plain", key, herr)
				}
				return
			}
			if err != nil {
				t.Fatalf("write %s: %v", key, err)
			}
			h, err := c.HeadObject(ctx, &s3.HeadObjectInput{
				Bucket: aws.String(r.bucket), Key: aws.String(key),
				SSECustomerAlgorithm: sse.alg, SSECustomerKey: sse.key, SSECustomerKeyMD5: sse.md5,
			})
			if err != nil {
				t.Fatalf("HEAD %s with the key: %v", key, err)
			}
			head := aws.ToString(h.ETag)
			t.Logf("write ETag %s, HEAD ETag %s", written, head)
			if !realQuirks().IsWrittenETag(strings.Trim(head, `"`), strings.Trim(written, `"`)) {
				t.Errorf("IsWrittenETag(%s, %s) = false: keyed writes of this provider fail their confirmation",
					head, written)
			}
			if aws.ToString(h.SSECustomerKeyMD5) != aws.ToString(sse.md5) {
				t.Errorf("HEAD %s echoes key MD5 %q, want %q", key, aws.ToString(h.SSECustomerKeyMD5),
					aws.ToString(sse.md5))
			}
		})
	}
	t.Run("empty objects in a bucket with a key", func(t *testing.T) { testRealEmptyKeyed(t, r, c) })
}

// testRealEmptyKeyed writes a folder and an empty file through the backend
// into a bucket with a default key: both succeed and are shown as they are
// stored, encrypted with the key, or plain where the provider keeps empty
// objects without it.
func testRealEmptyKeyed(t *testing.T, r realEnv, c *s3.Client) {
	keyID := r.b.importKey(t, "bucket", randomBytes(32))
	err := r.call(t, "key.setDefault", map[string]any{"keyId": keyID}, nil)
	if err != nil {
		t.Fatalf("key.setDefault: %v", err)
	}
	plain := realQuirks().StoresEmptyWithoutCustomerKey()
	var folder struct {
		Key string `json:"key"`
	}
	err = r.call(t, "object.createFolder", map[string]any{"prefix": r.k("empty/"), "name": "dir"}, &folder)
	if err != nil {
		t.Fatalf("object.createFolder: %v", err)
	}
	empty := filepath.Join(t.TempDir(), "empty.txt")
	writeFile(t, empty, "")
	if tr := r.upload(t, r.k("empty/empty.txt"), empty); tr.State != "done" {
		t.Fatalf("transfer.upload(empty.txt) = %+v, %v, want state done", tr, tr.Error)
	}
	for _, key := range []string{folder.Key, r.k("empty/empty.txt")} {
		var h objectHead
		if err := r.call(t, "object.head", map[string]any{"key": key}, &h); err != nil {
			t.Fatalf("object.head(%s): %v", key, err)
		}
		_, rawErr := c.HeadObject(Ctx(t), &s3.HeadObjectInput{Bucket: aws.String(r.bucket), Key: aws.String(key)})
		if plain {
			if h.Encryption.Mode != s3x.EncryptionNotDetected || h.Encryption.KeyID != "" || rawErr != nil {
				t.Errorf("%s: object.head encryption %+v, HEAD without a key %v; want plain", key,
					h.Encryption, rawErr)
			}
			continue
		}
		if h.Encryption.Mode != s3x.EncryptionCustomerKey || h.Encryption.KeyID != keyID || rawErr == nil {
			t.Errorf("%s: object.head encryption %+v, HEAD without a key %v; want the bucket's key", key,
				h.Encryption, rawErr)
		}
	}
}

var errStoredWithoutKey = errors.New("the write did not echo the customer key")

type sseC struct {
	alg, key, md5 *string
}

// realMultipartPut uploads body as a one-part multipart upload completed with
// noneMatch and returns the ETag of the result.
func realMultipartPut(
	ctx context.Context, c *s3.Client, bucket, key, body string, sse *sseC, noneMatch *string,
) (string, error) {
	var none sseC
	if sse == nil {
		sse = &none
	}
	up, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(bucket), Key: aws.String(key),
		SSECustomerAlgorithm: sse.alg, SSECustomerKey: sse.key, SSECustomerKeyMD5: sse.md5,
	})
	if err != nil {
		return "", err
	}
	abort := func() {
		_, _ = c.AbortMultipartUpload(context.WithoutCancel(ctx), &s3.AbortMultipartUploadInput{
			Bucket: aws.String(bucket), Key: aws.String(key), UploadId: up.UploadId,
		})
	}
	part, err := c.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: aws.String(bucket), Key: aws.String(key), UploadId: up.UploadId,
		PartNumber: aws.Int32(1), Body: bytes.NewReader([]byte(body)),
		SSECustomerAlgorithm: sse.alg, SSECustomerKey: sse.key, SSECustomerKeyMD5: sse.md5,
	})
	if err != nil {
		abort()
		return "", err
	}
	done, err := c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(bucket), Key: aws.String(key), UploadId: up.UploadId,
		IfNoneMatch: noneMatch,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{
			{PartNumber: aws.Int32(1), ETag: part.ETag},
		}},
		SSECustomerAlgorithm: sse.alg, SSECustomerKey: sse.key, SSECustomerKeyMD5: sse.md5,
	})
	if err != nil {
		abort()
		return "", err
	}
	return aws.ToString(done.ETag), nil
}

func httpStatusOf(err error) int {
	var re *awshttp.ResponseError
	if errors.As(err, &re) {
		return re.HTTPStatusCode()
	}
	return 0
}

func putPlain(t *testing.T, c *s3.Client, bucket, key, body string) {
	t.Helper()
	_, err := c.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("PutObject(%s): %v", key, err)
	}
}

func getPlain(t *testing.T, c *s3.Client, bucket, key string) string {
	t.Helper()
	out, err := c.GetObject(Ctx(t), &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		t.Fatalf("GetObject(%s): %v", key, err)
	}
	defer out.Body.Close()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatalf("GetObject(%s): %v", key, err)
	}
	return string(data)
}
