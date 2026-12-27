//go:build integration

package s3x

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/itest/stand"
	"octobucket/backend/internal/provider/rustfs"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/source/sourcetest"
)

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// standBuckets opens the buckets of a saved connection to the S3 test
// stand (RustFS, deploy/rustfs, make rustfs-up).
func standBuckets(t *testing.T) source.Buckets {
	t.Helper()
	endpoint := getenv("OCTO_TEST_S3_ENDPOINT", "http://127.0.0.1:19000")
	stand.Require(t, stand.S3, "run `make rustfs-up`", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/health", nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	})
	reg := testRegistry(t)
	m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
	if err != nil {
		t.Fatalf("conn.Open(): %v", err)
	}
	settings, err := json.Marshal(map[string]any{
		"endpoint":    endpoint,
		"accessKeyId": getenv("OCTO_TEST_S3_KEY", "octoroot"),
		"region":      getenv("OCTO_TEST_S3_REGION", "us-east-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	secret := getenv("OCTO_TEST_S3_SECRET", "octoroot-secret-0001")
	c, err := m.Create(t.Context(), conn.Input{Name: "rustfs", Provider: rustfs.ID, Settings: settings,
		Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	b, err := NewRuntime(NewClients(m, reg)).Buckets(t.Context(), c.ID)
	if err != nil {
		t.Fatalf("Buckets(): %v", err)
	}
	return b
}

func newBucket(t *testing.T, b source.Buckets) string {
	t.Helper()
	raw := make([]byte, 6)
	_, _ = rand.Read(raw)
	name := "objects-" + hex.EncodeToString(raw)
	created, err := b.Create(t.Context(), source.NewBucket{Name: name})
	if err != nil || created.Name != name || created.Created.IsZero() {
		t.Fatalf("Create(%s) = %+v, %v", name, created, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		err := b.Delete(ctx, name, source.DeleteBucketOptions{Force: true})
		if err != nil && rpc.AsError(err).Kind() != rpc.KindNotFound {
			t.Errorf("Delete(%s, force) = %v", name, err)
		}
	})
	return name
}

func TestObjectsContract(t *testing.T) {
	b := standBuckets(t)
	sourcetest.RunObjects(t, func(t *testing.T) source.Objects {
		objs, err := b.Objects(t.Context(), newBucket(t, b))
		if err != nil {
			t.Fatalf("Objects() = %v", err)
		}
		return objs
	}, sourcetest.WithLeftovers(func(t *testing.T, objs source.Objects) []string {
		o, ok := objs.(*objects)
		if !ok {
			t.Fatalf("Objects() = %T, want *objects", objs)
		}
		out, err := o.c.ListMultipartUploads(t.Context(),
			&s3.ListMultipartUploadsInput{Bucket: aws.String(o.bucket)})
		if err != nil {
			t.Fatalf("ListMultipartUploads(%s) = %v", o.bucket, err)
		}
		var left []string
		for _, u := range out.Uploads {
			left = append(left, aws.ToString(u.Key))
		}
		return left
	}))
}

func TestBuckets(t *testing.T) {
	b := standBuckets(t)
	name := newBucket(t, b)
	list, err := b.List(t.Context())
	if err != nil || !slices.ContainsFunc(list, func(x source.Bucket) bool { return x.Name == name }) {
		t.Errorf("List() = %v, %v, want it to have %s", list, err, name)
	}
	if err := b.CheckName("Bad_Name"); rpc.AsError(err).Kind() != rpc.KindValidation {
		t.Errorf("CheckName(Bad_Name) = %v, want a validation problem", err)
	}
	if err := b.CheckName("good-name"); err != nil {
		t.Errorf("CheckName(good-name) = %v, want nil", err)
	}

	objs, err := b.Objects(t.Context(), name)
	if err != nil {
		t.Fatalf("Objects(%s) = %v", name, err)
	}
	for i := range 3 {
		data := []byte(fmt.Sprint(i))
		if _, err := objs.Upload(t.Context(), fmt.Sprintf("f/%d", i), bytes.NewReader(data), 1, nil,
			source.WriteOptions{}); err != nil {
			t.Fatalf("Upload(f/%d) = %v", i, err)
		}
	}
	err = b.Delete(t.Context(), name, source.DeleteBucketOptions{})
	if rpc.AsError(err).Kind() != rpc.KindConflict {
		t.Errorf("Delete(%s) of a bucket with objects = %v, want a conflict", name, err)
	}
	recoverable, err := objs.(source.RecoverableDeletes).DeletesRecoverable(t.Context())
	if err != nil || recoverable {
		t.Errorf("DeletesRecoverable() without versioning = %v, %v, want false", recoverable, err)
	}

	src := source.BucketObject{Bucket: name, Ref: source.ObjectRef{Key: "f/1"}}
	other := newBucket(t, b)
	dst := source.BucketObject{Bucket: other, Ref: source.ObjectRef{Key: "copied"}}
	copied, err := b.(source.BucketCopier).Copy(t.Context(), src, dst, source.CopyOptions{})
	if err != nil || copied.Source.Size != 1 || copied.ETag == "" {
		t.Errorf("Copy(%s/f/1, %s/copied) = %+v, %v", name, other, copied, err)
	}

	var done int
	err = b.Delete(t.Context(), name, source.DeleteBucketOptions{Force: true,
		Progress: func(n int) { done = n }})
	if err != nil || done != 3 {
		t.Errorf("Delete(%s, force) = %v after %d removed, want nil after 3", name, err, done)
	}
}
