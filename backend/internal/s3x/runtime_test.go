package s3x

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

func minioTarget(t *testing.T, endpoint string, insecure bool, ca string) source.Target {
	t.Helper()
	p, _ := testRegistry(t).Provider(minio.ID)
	settings, err := json.Marshal(s3kind.Settings{Endpoint: endpoint, Region: "us-east-1",
		AccessKeyID: "AK", PathStyle: true, InsecureTLS: insecure, CACert: ca})
	if err != nil {
		t.Fatalf("json.Marshal(settings): %v", err)
	}
	return source.Target{Provider: p, Settings: settings, Secrets: map[string]creds.Secret{
		s3kind.SecretAccessKey: creds.NewSecret("sk"), s3kind.SessionToken: creds.NewSecret("tok"),
	}}
}

func TestRuntimeRemote(t *testing.T) {
	rt := NewRuntime(nil)
	r, err := rt.Remote(t.Context(), minioTarget(t, "http://h:9000", true, "PEM"),
		source.Location{Bucket: "b", Prefix: "p/"})
	if err != nil {
		t.Fatalf("Remote(): %v", err)
	}
	want := map[string]string{
		"TYPE": "s3", "PROVIDER": "Minio", "ENV_AUTH": "false", "ACCESS_KEY_ID": "AK",
		"SECRET_ACCESS_KEY": "sk", "SESSION_TOKEN": "tok", "REGION": "us-east-1",
		"FORCE_PATH_STYLE": "true", "NO_CHECK_BUCKET": "true", "ENDPOINT": "http://h:9000",
		"OVERRIDE.NO_CHECK_CERTIFICATE": "true",
	}
	if diff := cmp.Diff(want, r.Config); diff != "" {
		t.Errorf("Remote().Config mismatch (-want +got):\n%s", diff)
	}
	if r.Path != "b/p/" {
		t.Errorf("Remote().Path = %q, want %q", r.Path, "b/p/")
	}
	if len(r.CACerts) != 1 {
		t.Errorf("len(Remote().CACerts) = %d, want 1", len(r.CACerts))
	}
	if len(r.Secrets) != 2 {
		t.Errorf("len(Remote().Secrets) = %d, want 2", len(r.Secrets))
	}
}

// A connection that verifies certificates keeps rclone's default.
func TestRuntimeRemoteVerifiesTLS(t *testing.T) {
	r, err := NewRuntime(nil).Remote(t.Context(), minioTarget(t, "https://h:9000", false, ""),
		source.Location{Bucket: "b"})
	if err != nil {
		t.Fatalf("Remote(): %v", err)
	}
	if v, ok := r.Config["OVERRIDE.NO_CHECK_CERTIFICATE"]; ok {
		t.Errorf("Remote().Config[OVERRIDE.NO_CHECK_CERTIFICATE] = %q, want unset", v)
	}
}

func TestRuntimeTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<ListAllMyBucketsResult><Buckets></Buckets></ListAllMyBucketsResult>`))
	}))
	defer srv.Close()
	reg := testRegistry(t)
	rt := NewRuntime(&Clients{providers: reg})
	res, err := rt.Test(t.Context(), minioTarget(t, srv.URL, true, ""))
	if err != nil {
		t.Fatalf("Test(): %v", err)
	}
	switch {
	case res.BucketCount == nil:
		t.Error("Test().BucketCount = nil, want 0")
	case *res.BucketCount != 0:
		t.Errorf("Test().BucketCount = %d, want 0", *res.BucketCount)
	}
	if diff := cmp.Diff([]string{"insecureTls"}, res.Warnings); diff != "" {
		t.Errorf("Test().Warnings mismatch (-want +got):\n%s", diff)
	}
	if len(res.Features) != len(source.Features()) {
		t.Fatalf("len(Test().Features) = %d, want %d", len(res.Features), len(source.Features()))
	}
	for _, f := range res.Features {
		if f.ID == source.FeatureSSEC && f.Source == source.OriginProbe && f.Reason == source.ReasonSSECHTTPSOnly {
			continue
		}
		if f.Source != source.OriginMatrix {
			t.Errorf("Test() feature %+v: Source = %v, want %v (no bucket, nothing probed)",
				f, f.Source, source.OriginMatrix)
		}
	}
}

type redirectTransport func(*http.Request) (*http.Response, error)

func (f redirectTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCustomerKeyTransportStopsBeforeHTTPAndRedirects(t *testing.T) {
	for _, header := range []string{"X-Amz-Server-Side-Encryption-Customer-Key", "X-Amz-Copy-Source-Server-Side-Encryption-Customer-Key"} {
		t.Run(header, func(t *testing.T) {
			c, err := HTTPClient(s3kind.Settings{})
			if err != nil {
				t.Fatal(err)
			}
			var sent int
			tr := c.Transport.(customerKeyTransport)
			tr.next = redirectTransport(func(r *http.Request) (*http.Response, error) {
				sent++
				if r.URL.Host != "expected.test" || r.URL.Scheme != "https" {
					t.Fatal("unexpected outgoing request", r.URL)
				}
				return &http.Response{StatusCode: 307, Header: http.Header{"Location": []string{"http://elsewhere.test/key"}}, Body: http.NoBody, Request: r}, nil
			})
			c.Transport = tr
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://expected.test/key", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(header, "synthetic-key")
			if _, err := c.Do(req); err == nil || sent != 0 {
				t.Fatalf("HTTP err=%v requests=%d", err, sent)
			}
			req.URL.Scheme = "https"
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 307 || sent != 1 {
				t.Fatalf("redirect status=%d requests=%d", resp.StatusCode, sent)
			}
		})
	}
}

func TestRuntimeRemoteRefusesToExportCustomerKey(t *testing.T) {
	loc := source.Location{Bucket: "b", CustomerKey: creds.NewSecret(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))}
	for _, endpoint := range []string{"http://example.test", "https://example.test"} {
		target := minioTarget(t, endpoint, false, "")
		r, err := NewRuntime(nil).Remote(t.Context(), target, loc)
		if err == nil || rpc.AsError(err).Data.Detail != problemJobKeyRedirect || len(r.Config) != 0 || len(r.Secrets) != 0 {
			t.Fatal("key-bearing remote returned configuration or unexpected error", err)
		}
	}
}

func TestSDKCannotSendCustomerKeyOnHTTP(t *testing.T) {
	hc, err := HTTPClient(s3kind.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	var sent int
	tr := hc.Transport.(customerKeyTransport)
	tr.next = redirectTransport(func(*http.Request) (*http.Response, error) {
		sent++
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: http.NoBody}, nil
	})
	hc.Transport = tr
	sdk := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String("http://storage.test"),
		UsePathStyle: true, HTTPClient: hc, Credentials: aws.AnonymousCredentials{}, RetryMaxAttempts: 1})
	key, err := NewCustomerKey(bytes.Repeat([]byte{1}, CustomerKeySize))
	if err != nil {
		t.Fatal(err)
	}
	put := &s3.PutObjectInput{Bucket: aws.String("bucket"), Key: aws.String("key")}
	acc := Access{Key: &key}
	acc.ApplyPut(put)
	copyIn := &s3.CopyObjectInput{Bucket: put.Bucket, Key: put.Key, CopySource: aws.String("src/key")}
	applyCopy(copyIn, acc, Access{})
	_, writeErr := sdk.PutObject(t.Context(), put)
	_, copyErr := sdk.CopyObject(t.Context(), copyIn)
	for _, err := range []error{writeErr, copyErr} {
		if err == nil || !strings.Contains(err.Error(), "require HTTPS") {
			t.Fatalf("unexpected SDK result %v", err)
		}
	}
	if sent != 0 {
		t.Fatalf("SDK transport sent %d requests", sent)
	}
}
