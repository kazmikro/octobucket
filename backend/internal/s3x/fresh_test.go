package s3x

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/provider/hetzner"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
)

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

func agedBucket(age time.Duration) BucketAgeFunc {
	return func(bucket string) (time.Duration, bool) { return age, bucket == "b" }
}

func headB(ctx context.Context, c *s3.Client) error {
	_, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("b"), Key: aws.String("k")})
	return err
}

// The core applies the provider's FreshBucket quirk to a HEAD of an object.
func TestFreshBucketHead(t *testing.T) {
	notFound, found := status(http.StatusNotFound), status(http.StatusOK)
	tests := []struct {
		name         string
		giveProvider string
		giveAge      BucketAgeFunc
		giveScript   []http.HandlerFunc
		wantErr      bool
		wantCalls    int
	}{
		{
			name:         "young bucket",
			giveProvider: hetzner.ID,
			giveAge:      agedBucket(time.Minute),
			giveScript:   []http.HandlerFunc{notFound, found},
			wantCalls:    2,
		},
		{
			name:         "young bucket, still missing",
			giveProvider: hetzner.ID,
			giveAge:      agedBucket(time.Minute),
			giveScript:   []http.HandlerFunc{notFound},
			wantErr:      true,
			wantCalls:    3,
		},
		{
			name:         "old bucket",
			giveProvider: hetzner.ID,
			giveAge:      agedBucket(time.Hour),
			giveScript:   []http.HandlerFunc{notFound, found},
			wantErr:      true,
			wantCalls:    1,
		},
		{
			name:         "unknown age",
			giveProvider: hetzner.ID,
			giveScript:   []http.HandlerFunc{notFound, found},
			wantErr:      true,
			wantCalls:    1,
		},
		{
			name:         "other provider",
			giveProvider: minio.ID,
			giveAge:      agedBucket(time.Minute),
			giveScript:   []http.HandlerFunc{notFound, found},
			wantErr:      true,
			wantCalls:    1,
		},
		{
			name:         "other error",
			giveProvider: hetzner.ID,
			giveAge:      agedBucket(time.Minute),
			giveScript:   []http.HandlerFunc{status(http.StatusForbidden), found},
			wantErr:      true,
			wantCalls:    1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeS3{script: tt.giveScript}
			c := newFakeClientWith(t, f, tt.giveProvider, ClientOptions{BucketAge: tt.giveAge})
			err := headB(t.Context(), c)
			if (err != nil) != tt.wantErr {
				t.Errorf("HeadObject() = %v, want error %v", err, tt.wantErr)
			}
			if f.calls != tt.wantCalls {
				t.Errorf("HeadObject() made %d requests, want %d", f.calls, tt.wantCalls)
			}
			if err != nil && tt.wantCalls == 3 && rpc.AsError(MapError(err)).Kind() != rpc.KindNotFound {
				t.Errorf("MapError(%v) = %v, want kind %s", err, MapError(err), rpc.KindNotFound)
			}
		})
	}
}

func TestFreshBucketOnlyHeadObject(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{status(http.StatusNotFound), status(http.StatusOK)}}
	c := newFakeClientWith(t, f, hetzner.ID, ClientOptions{BucketAge: agedBucket(time.Minute)})
	_, err := c.HeadBucket(t.Context(), &s3.HeadBucketInput{Bucket: aws.String("b")})
	if err == nil {
		t.Error("HeadBucket() = nil error, want the 404")
	}
	if f.calls != 1 {
		t.Errorf("HeadBucket() made %d requests, want 1", f.calls)
	}
}

func TestFreshBucketWaitHonoursCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := &fakeS3{script: []http.HandlerFunc{func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		w.WriteHeader(http.StatusNotFound)
	}}}
	c := newFakeClientWith(t, f, hetzner.ID, ClientOptions{BucketAge: agedBucket(time.Minute)})
	start := time.Now()
	err := headB(ctx, c)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("HeadObject() = %v, want context.Canceled", err)
	}
	if f.calls != 1 {
		t.Errorf("HeadObject() made %d requests, want 1", f.calls)
	}
	if d := time.Since(start); d > 250*time.Millisecond {
		t.Errorf("HeadObject() returned after %v: the wait ignored the cancel", d)
	}
}

func TestClientsBucketAge(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	cl := &Clients{created: make(map[string]map[string]time.Time), gen: make(map[string]uint64),
		now: func() time.Time { return now }}
	cl.SetBuckets("c", []Bucket{{Name: "old", Created: now.Add(-48 * time.Hour)}})
	cl.AddBucket("c", "new")
	now = now.Add(2 * time.Minute)
	age := cl.bucketAge("c")
	if a, ok := age("new"); !ok || a != 2*time.Minute {
		t.Errorf("age(new) = %v, %v; want %v, true", a, ok, 2*time.Minute)
	}
	if a, ok := age("old"); !ok || a != 48*time.Hour+2*time.Minute {
		t.Errorf("age(old) = %v, %v; want %v, true", a, ok, 48*time.Hour+2*time.Minute)
	}
	if _, ok := cl.bucketAge("other")("new"); ok {
		t.Error("bucketAge(other)(new) is known, want unknown: another connection")
	}

	// The fresh bucket is not listed yet; the old one is gone.
	cl.SetBuckets("c", nil)
	if _, ok := age("new"); !ok {
		t.Error("age(new) is unknown after an empty listing, want known: the bucket is fresh")
	}
	if _, ok := age("old"); ok {
		t.Error("age(old) is known after an empty listing, want unknown")
	}
	now = now.Add(time.Hour)
	cl.SetBuckets("c", nil)
	if _, ok := age("new"); ok {
		t.Error("age(new) is known after an hour unlisted, want unknown")
	}

	cl.AddBucket("c", "x")
	cl.Invalidate("c")
	if _, ok := age("x"); ok {
		t.Error("age(x) is known after Invalidate, want unknown")
	}
}
