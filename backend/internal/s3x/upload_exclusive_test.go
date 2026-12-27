package s3x

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

type uploadClientFunc func(*http.Request) (*http.Response, error)

func (f uploadClientFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestUploadIfAbsentAtPublication(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
	}{{"single", 1}, {"multipart", PartSize + 1}} {
		t.Run(tc.name, func(t *testing.T) {
			checked := false
			client := s3.New(s3.Options{
				Region: "us-east-1", Credentials: aws.AnonymousCredentials{}, UsePathStyle: true,
				BaseEndpoint: aws.String("https://unit.invalid"),
				HTTPClient: uploadClientFunc(func(r *http.Request) (*http.Response, error) {
					if r.Body != nil {
						if _, err := io.Copy(io.Discard, r.Body); err != nil {
							return nil, err
						}
					}
					q := r.URL.Query()
					var body string
					res := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
					switch {
					case r.Method == http.MethodPost && q.Has("uploads"):
						body = "<InitiateMultipartUploadResult><UploadId>u</UploadId></InitiateMultipartUploadResult>"
					case r.Method == http.MethodPut && q.Has("partNumber"):
						res.Header.Set("ETag", `"part"`)
					case r.Method == http.MethodDelete && q.Has("uploadId"):
						res.StatusCode = http.StatusNoContent
					case r.Method == http.MethodPut || r.Method == http.MethodPost && q.Has("uploadId"):
						checked = true
						if cond := r.Header.Get("If-None-Match"); cond != "*" {
							t.Errorf("publication lacks If-None-Match: %q", cond)
						}
						res.StatusCode = http.StatusPreconditionFailed
						body = "<Error><Code>PreconditionFailed</Code></Error>"
					default:
						t.Errorf("unexpected request %s %s", r.Method, r.URL)
					}
					res.Body = io.NopCloser(strings.NewReader(body))
					return res, nil
				}),
			})
			file := bytes.NewReader(make([]byte, tc.size))
			_, err := upload(t.Context(), client, nil, "bucket", "key", io.NewSectionReader(file, 0, int64(tc.size)), nil, source.WriteOptions{IfAbsent: true})
			if !checked || err == nil || rpc.AsError(err).Kind() != rpc.KindConflict {
				t.Fatalf("checked=%t error=%v", checked, err)
			}
		})
	}
}
