package s3x

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/creds"
	awsprovider "octobucket/backend/internal/provider/aws"
	"octobucket/backend/internal/provider/hetzner"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// fakeS3 answers every request with the next handler of its script (the
// last one repeats) and records how many keys each DeleteObjects carried.
type fakeS3 struct {
	mu      sync.Mutex
	script  []http.HandlerFunc
	calls   int
	deletes []int
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	h := f.script[min(f.calls, len(f.script)-1)]
	f.calls++
	if r.URL.Query().Has("delete") {
		f.deletes = append(f.deletes, strings.Count(string(body), "<Object>"))
	}
	f.mu.Unlock()
	h(w, r)
}

func newFakeClient(t *testing.T, f *fakeS3) *s3.Client {
	t.Helper()
	return newFakeClientOf(t, f, hetzner.ID)
}

func newFakeClientOf(t *testing.T, f *fakeS3, providerID string) *s3.Client {
	t.Helper()
	return newFakeClientWith(t, f, providerID, ClientOptions{})
}

func newFakeClientWith(t *testing.T, f *fakeS3, providerID string, o ClientOptions) *s3.Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := NewClient(s3kind.QuirksOf(testRegistry(t), providerID),
		s3kind.Settings{Endpoint: srv.URL, Region: "fsn1", AccessKeyID: "AK", PathStyle: true},
		s3kind.Secrets{SecretAccessKey: creds.NewSecret("s")}, o)
	if err != nil {
		t.Fatalf("NewClient(): %v", err)
	}
	return c
}

func noSuchBucket(message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		msg := ""
		if message != "" {
			msg = "<Message>" + message + "</Message>"
		}
		fmt.Fprintf(w, `<?xml version="1.0"?><Error><Code>NoSuchBucket</Code>%s</Error>`, msg)
	}
}

func ok(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, `<?xml version="1.0"?><DeleteResult></DeleteResult>`)
}

// brokenOff accepts the request and cuts the answer off, as Hetzner does
// with a DeleteObjects that runs longer than 60 s.
func brokenOff(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Length", "1000")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, `<?xml version="1.0"?><DeleteRes`)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	panic(http.ErrAbortHandler)
}

// The fake client is a Hetzner one: these check that the core applies the
// provider's retry rule.
func TestPhantomNoSuchBucketIsRetried(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{noSuchBucket(""), ok}}
	c := newFakeClient(t, f)
	_, err := c.PutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader([]byte("x")),
	})
	if err != nil {
		t.Errorf("PutObject() = %v, want success", err)
	}
	if f.calls != 2 {
		t.Errorf("PutObject() made %d requests, want 2", f.calls)
	}
}

func TestPhantomNoSuchBucketIsHetznerOnly(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{noSuchBucket(""), ok}}
	c := newFakeClientOf(t, f, minio.ID)
	_, err := c.PutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader([]byte("x")),
	})
	if err == nil {
		t.Error("PutObject() = nil error, want NoSuchBucket")
	}
	if f.calls != 1 {
		t.Errorf("PutObject() made %d requests, want 1", f.calls)
	}
}

func TestRealNoSuchBucketIsNotRetried(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{noSuchBucket("The specified bucket does not exist.")}}
	c := newFakeClient(t, f)
	_, err := c.PutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader([]byte("x")),
	})
	if err == nil {
		t.Error("PutObject() = nil error, want NoSuchBucket")
	}
	if f.calls != 1 {
		t.Errorf("PutObject() made %d requests, want 1", f.calls)
	}
}

func ids(n int, versioned bool) []types.ObjectIdentifier {
	out := make([]types.ObjectIdentifier, n)
	for i := range out {
		out[i].Key = aws.String(fmt.Sprintf("k%d", i))
		if versioned {
			out[i].VersionId = aws.String(fmt.Sprintf("v%d", i))
		}
	}
	return out
}

func TestDeleteBatchSendsChunks(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{ok}}
	n, errs, err := deleteBatch(t.Context(), newFakeClient(t, f), "b", ids(250, true), 100)
	if err != nil {
		t.Fatalf("deleteBatch(): %v", err)
	}
	if len(errs) != 0 {
		t.Errorf("deleteBatch() errors = %v, want none", errs)
	}
	if n != 250 {
		t.Errorf("deleteBatch() deleted %d, want 250", n)
	}
	if diff := cmp.Diff([]int{100, 100, 50}, f.deletes); diff != "" {
		t.Errorf("deleteBatch() chunks mismatch (-want +got):\n%s", diff)
	}
}

func TestDeleteBatchResendsVersionsWhenTheAnswerBreaksOff(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{brokenOff, ok}}
	n, _, err := deleteBatch(t.Context(), newFakeClient(t, f), "b", ids(10, true), 100)
	if err != nil {
		t.Fatalf("deleteBatch(): %v", err)
	}
	if n != 10 {
		t.Errorf("deleteBatch() deleted %d, want 10", n)
	}
	if len(f.deletes) != 2 {
		t.Errorf("deleteBatch() made %d requests, want 2", len(f.deletes))
	}
}

// Deleting a key again in a versioned bucket would add a second delete marker.
func TestDeleteBatchDoesNotResendKeys(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{brokenOff, ok}}
	_, _, err := deleteBatch(t.Context(), newFakeClient(t, f), "b", ids(10, false), 100)
	if err == nil {
		t.Error("deleteBatch() = nil error, want the broken-off answer")
	}
	if len(f.deletes) != 1 {
		t.Errorf("deleteBatch() made %d requests, want 1", len(f.deletes))
	}
}

// The core applies the provider's bucket creation quirk: AWS needs the
// namespace header for names in an account's own namespace.
func TestCreateBucketSendsTheNamespaceOnAWS(t *testing.T) {
	tests := []struct {
		giveProvider, giveName, want string
	}{
		{awsprovider.ID, "logs-111122223333-eu-central-1-an", "account-regional"},
		{awsprovider.ID, "logs", ""},
		{minio.ID, "logs-111122223333-eu-central-1-an", ""},
	}
	for _, tt := range tests {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				got = r.Header.Get("X-Amz-Bucket-Namespace")
			}
		}))
		q := s3kind.QuirksOf(testRegistry(t), tt.giveProvider)
		c, err := NewClient(q, s3kind.Settings{Endpoint: srv.URL,
			Region: "eu-central-1", AccessKeyID: "AK", PathStyle: true},
			s3kind.Secrets{SecretAccessKey: creds.NewSecret("s")}, ClientOptions{})
		if err != nil {
			t.Fatalf("NewClient(%s): %v", tt.giveProvider, err)
		}
		err = CreateBucket(t.Context(), c, q, NewBucket{Name: tt.giveName, Region: "eu-central-1"})
		srv.Close()
		if err != nil {
			t.Errorf("CreateBucket(%s, %s): %v", tt.giveProvider, tt.giveName, err)
		}
		if got != tt.want {
			t.Errorf("CreateBucket(%s, %s) X-Amz-Bucket-Namespace = %q, want %q",
				tt.giveProvider, tt.giveName, got, tt.want)
		}
	}
}

// The core sends a LocationConstraint where the provider asks for one.
func TestCreateBucketNamesTheRegionOnAWS(t *testing.T) {
	tests := []struct {
		giveProvider, giveRegion string
		want                     bool
	}{
		{awsprovider.ID, "eu-central-1", true},
		{awsprovider.ID, "us-east-1", false},
		{minio.ID, "eu-central-1", false},
	}
	for _, tt := range tests {
		var body string
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				b, _ := io.ReadAll(r.Body)
				body = string(b)
			}
		}))
		q := s3kind.QuirksOf(testRegistry(t), tt.giveProvider)
		c, err := NewClient(q, s3kind.Settings{Endpoint: srv.URL,
			Region: tt.giveRegion, AccessKeyID: "AK", PathStyle: true},
			s3kind.Secrets{SecretAccessKey: creds.NewSecret("s")}, ClientOptions{})
		if err != nil {
			t.Fatalf("NewClient(%s): %v", tt.giveProvider, err)
		}
		err = CreateBucket(t.Context(), c, q, NewBucket{Name: "logs", Region: tt.giveRegion})
		srv.Close()
		if err != nil {
			t.Errorf("CreateBucket(%s, %s): %v", tt.giveProvider, tt.giveRegion, err)
		}
		got := strings.Contains(body, "<LocationConstraint>"+tt.giveRegion+"</LocationConstraint>")
		if got != tt.want {
			t.Errorf("CreateBucket(%s, %s) sent LocationConstraint = %v, want %v (body %q)",
				tt.giveProvider, tt.giveRegion, got, tt.want, body)
		}
	}
}

func apiError(status int, code, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `<?xml version="1.0"?><Error><Code>%s</Code><Message>%s</Message></Error>`,
			code, message)
	}
}

const sseCBlockedMessage = "because this bucket has blocked upload requests that specify " +
	"Server Side Encryption with Customer provided keys (SSE-C)"

// Errors only one provider produces are classified by the provider of the
// client, after the retries and through the SDK's wrapping.
func TestMapErrorAsksTheProvider(t *testing.T) {
	tests := []struct {
		name         string
		giveProvider string
		giveAnswer   http.HandlerFunc
		wantKind     string
		wantDetail   string
	}{
		{
			name:         "SSE-C blocked",
			giveProvider: awsprovider.ID,
			giveAnswer:   apiError(http.StatusForbidden, "AccessDenied", sseCBlockedMessage),
			wantKind:     rpc.KindAccessDenied,
			wantDetail:   awsprovider.DetailSSECBlocked,
		},
		{
			name:         "missing namespace header",
			giveProvider: awsprovider.ID,
			giveAnswer:   apiError(http.StatusBadRequest, "MissingNamespaceHeader", "header missing"),
			wantKind:     rpc.KindValidation,
			wantDetail:   "MissingNamespaceHeader",
		},
		{
			name:         "plain access denied",
			giveProvider: awsprovider.ID,
			giveAnswer:   apiError(http.StatusForbidden, "AccessDenied", "Access Denied"),
			wantKind:     rpc.KindAccessDenied,
			wantDetail:   "AccessDenied",
		},
		{
			name:         "another provider",
			giveProvider: minio.ID,
			giveAnswer:   apiError(http.StatusForbidden, "AccessDenied", sseCBlockedMessage),
			wantKind:     rpc.KindAccessDenied,
			wantDetail:   "AccessDenied",
		},
		{
			name:         "after retries",
			giveProvider: awsprovider.ID,
			giveAnswer:   apiError(http.StatusServiceUnavailable, "SlowDown", "slow down"),
			wantKind:     rpc.KindInternal,
			wantDetail:   "SlowDown",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeS3{script: []http.HandlerFunc{tt.giveAnswer}}
			_, err := newFakeClientOf(t, f, tt.giveProvider).PutObject(t.Context(), &s3.PutObjectInput{
				Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader([]byte("x")),
			})
			re := rpc.AsError(MapError(err))
			if re.Kind() != tt.wantKind {
				t.Errorf("MapError(%v) kind = %s, want %s", err, re.Kind(), tt.wantKind)
			}
			if re.Data.Detail != tt.wantDetail {
				t.Errorf("MapError(%v) detail = %q, want %q", err, re.Data.Detail, tt.wantDetail)
			}
		})
	}
}

// A provider error that is retried first is classified once the retries are spent.
func TestClassifiedAfterRetries(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{
		apiError(http.StatusServiceUnavailable, "SlowDown", "slow down"),
		apiError(http.StatusForbidden, "AccessDenied", sseCBlockedMessage),
	}}
	_, err := newFakeClientOf(t, f, awsprovider.ID).PutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader([]byte("x")),
	})
	re := rpc.AsError(MapError(err))
	if f.calls != 2 {
		t.Errorf("PutObject() made %d requests, want 2", f.calls)
	}
	if re.Data.Detail != awsprovider.DetailSSECBlocked {
		t.Errorf("MapError(%v) detail = %q, want %q", err, re.Data.Detail, awsprovider.DetailSSECBlocked)
	}
	if !isCode(err, "AccessDenied") {
		t.Errorf("isCode(%v, AccessDenied) = false, want true: the S3 error code is hidden", err)
	}
}
