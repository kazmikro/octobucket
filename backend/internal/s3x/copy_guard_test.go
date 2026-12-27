package s3x

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	awsprovider "octobucket/backend/internal/provider/aws"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

func copyModel(serve func(*http.Request, http.Header) (int, string)) *s3.Client {
	return s3.New(s3.Options{
		Region: "us-east-1", Credentials: aws.AnonymousCredentials{}, UsePathStyle: true, BaseEndpoint: aws.String("https://unit.invalid"),
		HTTPClient: uploadClientFunc(func(r *http.Request) (*http.Response, error) {
			h := http.Header{}
			status, body := serve(r, h)
			return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
		}),
	})
}

func TestMultipartCopyRejectsChangedSource(t *testing.T) {
	current := `"original"`
	parts := 0
	aborted := false
	published := false
	c := copyModel(func(r *http.Request, h http.Header) (int, string) {
		q := r.URL.Query()
		switch {
		case r.Method == "HEAD":
			h.Set("Content-Length", "4")
			h.Set("ETag", current)
			return 200, ""
		case q.Has("tagging"):
			return 200, "<Tagging><TagSet/></Tagging>"
		case q.Has("uploads"):
			return 200, "<InitiateMultipartUploadResult><UploadId>u</UploadId></InitiateMultipartUploadResult>"
		case q.Has("partNumber"):
			parts++
			if condition := r.Header.Get("X-Amz-Copy-Source-If-Match"); condition != current {
				if parts == 1 {
					t.Fatalf("first part condition %q does not match %s", condition, current)
				}
				return 412, "<Error><Code>PreconditionFailed</Code></Error>"
			}
			current = `"replacement"`
			return 200, `<CopyPartResult><ETag>"p"</ETag></CopyPartResult>`
		case r.Method == "DELETE":
			aborted = true
			return 204, ""
		default:
			published = true
			return 200, `<CompleteMultipartUploadResult><ETag>"bad"</ETag></CompleteMultipartUploadResult>`
		}
	})
	_, err := copyObject(t.Context(), c, c, ObjectRef{Bucket: "a", Key: "src"}, "b", "dst", Access{}, Access{}, 2, copyConditions{quirks: awsprovider.New().Quirks()})
	if rpc.AsError(err).Kind() != rpc.KindConflict || parts != 2 || !aborted || published {
		t.Fatalf("copy=%v parts=%d aborted=%t published=%t", err, parts, aborted, published)
	}
}

func TestCopyPinsVersionFromHead(t *testing.T) {
	copied := false
	c := copyModel(func(r *http.Request, h http.Header) (int, string) {
		if r.Method == "HEAD" {
			h.Set("Content-Length", "1")
			h.Set("ETag", `"same"`)
			h.Set("X-Amz-Version-Id", "v1")
			return 200, ""
		}
		copied = true
		if r.URL.Path != "/b//archive/dst" {
			t.Fatalf("changed destination %q", r.URL.Path)
		}
		if got := r.Header.Get("X-Amz-Copy-Source"); got != "a/src?versionId=v1" {
			t.Errorf("source %q", got)
		}
		return 200, `<CopyObjectResult><ETag>"dst"</ETag></CopyObjectResult>`
	})
	res, err := CopyObject(t.Context(), c, c, ObjectRef{Bucket: "a", Key: "src"}, "b", "/archive/dst", Access{}, Access{}, 0)
	if err != nil || !copied || res.Source.VersionID != "v1" {
		t.Fatalf("copy=%+v, %v", res, err)
	}
}

func TestDeleteCopiedProtectsSource(t *testing.T) {
	for _, tt := range []struct {
		name, version, versioning, current, kind string
		wantDelete                               bool
	}{
		{"replaced source", "", "", `"new"`, rpc.KindConflict, true},
		{"matching source", "", "", `"old"`, "", true},
		{"old object in now-versioned bucket", "", "Enabled", `"old"`, rpc.KindConflict, false},
		{"versioned object", "v1", "Enabled", `"old"`, rpc.KindConflict, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			attempted := false
			current := tt.current
			c := copyModel(func(r *http.Request, h http.Header) (int, string) {
				if r.Method == "GET" && r.URL.Query().Has("versioning") {
					return 200, "<VersioningConfiguration><Status>" + tt.versioning + "</Status></VersioningConfiguration>"
				}
				if r.Method != "DELETE" || r.URL.Path != "/a/src" {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				}
				attempted = true
				if r.Header.Get("If-Match") != current {
					return 412, "<Error><Code>PreconditionFailed</Code></Error>"
				}
				current = ""
				return 204, ""
			})
			o := objects{c: c, bucket: "a", quirks: awsprovider.New().Quirks()}
			err := o.DeleteCopied(t.Context(), source.ObjectInfo{Key: "src", ETag: "old", VersionID: tt.version})
			kind := ""
			if err != nil {
				kind = rpc.AsError(err).Kind()
			}
			if kind != tt.kind || attempted != tt.wantDelete || (current == "") != (err == nil) {
				t.Fatalf("error=%v attempted=%t content=%q", err, attempted, current)
			}
		})
	}
}

func TestUnconfirmedCopyIsAnError(t *testing.T) {
	c := copyModel(func(r *http.Request, h http.Header) (int, string) {
		if r.Method == "HEAD" {
			h.Set("ETag", `"one"`)
			h.Set("Content-Length", "1")
			return 200, ""
		}
		return 200, "<CopyObjectResult/>"
	})
	_, err := CopyObject(t.Context(), c, c, ObjectRef{Bucket: "a", Key: "src"}, "b", "dst", Access{}, Access{}, 0)
	if err == nil || rpc.AsError(err).Kind() != rpc.KindProtocol {
		t.Fatalf("copy without confirmation = %v", err)
	}
}
