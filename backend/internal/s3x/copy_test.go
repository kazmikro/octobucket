package s3x

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/hetzner"
	"octobucket/backend/internal/s3kind"
)

// copyServer is a fake S3 that holds one object of size bytes and answers
// what a copy asks, recording each request as "METHOD /path?query".
type copyServer struct {
	size int64

	mu       sync.Mutex
	requests []string
	sources  []string // x-amz-copy-source of each copy request
	tagging  []string // x-amz-tagging of each request that had one
}

func (s *copyServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	line := r.Method + " " + r.URL.Path
	if r.URL.RawQuery != "" {
		line += "?" + r.URL.RawQuery
	}
	s.requests = append(s.requests, line)
	if src := r.Header.Get("X-Amz-Copy-Source"); src != "" {
		s.sources = append(s.sources, src)
	}
	if tg := r.Header.Get("X-Amz-Tagging"); tg != "" {
		s.tagging = append(s.tagging, tg)
	}
	s.mu.Unlock()
	switch {
	case r.Method == http.MethodHead:
		w.Header().Set("Content-Length", strconv.FormatInt(s.size, 10))
		w.Header().Set("ETag", `"src"`)
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("X-Amz-Meta-Owner", "qa")
	case r.Method == http.MethodGet && q.Has("tagging"):
		fmt.Fprint(w, `<Tagging><TagSet><Tag><Key>team</Key><Value>ops</Value></Tag></TagSet></Tagging>`)
	case r.Method == http.MethodPost && q.Has("uploads"):
		fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>u1</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == http.MethodPut && q.Has("partNumber"):
		fmt.Fprintf(w, `<CopyPartResult><ETag>"p%s"</ETag></CopyPartResult>`, q.Get("partNumber"))
	case r.Method == http.MethodPost && q.Has("uploadId"):
		w.Header().Set("X-Amz-Version-Id", "v-multi")
		fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"multi-2"</ETag></CompleteMultipartUploadResult>`)
	case r.Method == http.MethodPut:
		w.Header().Set("X-Amz-Version-Id", "v-single")
		fmt.Fprint(w, `<CopyObjectResult><ETag>"single"</ETag></CopyObjectResult>`)
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func (s *copyServer) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func newServerClient(t *testing.T, h http.Handler) *s3.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient(s3kind.QuirksOf(testRegistry(t), hetzner.ID),
		s3kind.Settings{Endpoint: srv.URL, Region: "fsn1", AccessKeyID: "AK", PathStyle: true},
		s3kind.Secrets{SecretAccessKey: creds.NewSecret("s")}, ClientOptions{})
	if err != nil {
		t.Fatalf("NewClient(): %v", err)
	}
	return c
}

func TestCopyObject(t *testing.T) {
	tests := []struct {
		name          string
		giveRef       ObjectRef
		giveSize      int64
		giveCopyLimit int64
		wantSource    string
		wantSrc       []string // requests to the source's server
		wantDst       []string // requests to the destination's server
		wantVersion   string
		wantETag      string
	}{
		{
			name:        "single copy",
			giveRef:     ObjectRef{Bucket: "src", Key: "a dir/f+1.txt"},
			giveSize:    10,
			wantSource:  "src/a%20dir/f+1.txt",
			wantSrc:     []string{"HEAD /src/a dir/f+1.txt"},
			wantDst:     []string{"PUT /dst/new/f.txt?x-id=CopyObject"},
			wantVersion: "v-single", wantETag: "single",
		},
		{
			name:        "a version",
			giveRef:     ObjectRef{Bucket: "src", Key: "f", VersionID: "v 1"},
			giveSize:    10,
			wantSource:  "src/f?versionId=v+1",
			wantSrc:     []string{"HEAD /src/f?versionId=v%201"},
			wantDst:     []string{"PUT /dst/new/f.txt?x-id=CopyObject"},
			wantVersion: "v-single", wantETag: "single",
		},
		{
			name:          "multipart copy",
			giveRef:       ObjectRef{Bucket: "src", Key: "big"},
			giveSize:      25,
			giveCopyLimit: 10,
			wantSource:    "src/big",
			wantSrc:       []string{"HEAD /src/big", "GET /src/big?tagging="},
			wantDst: []string{
				"POST /dst/new/f.txt?uploads=",
				"PUT /dst/new/f.txt?partNumber=1&uploadId=u1&x-id=UploadPartCopy",
				"PUT /dst/new/f.txt?partNumber=2&uploadId=u1&x-id=UploadPartCopy",
				"PUT /dst/new/f.txt?partNumber=3&uploadId=u1&x-id=UploadPartCopy",
				"POST /dst/new/f.txt?uploadId=u1",
			},
			wantVersion: "v-multi", wantETag: "multi-2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, dst := &copyServer{size: tt.giveSize}, &copyServer{size: tt.giveSize}
			srcC, dstC := newServerClient(t, src), newServerClient(t, dst)
			got, err := CopyObject(t.Context(), srcC, dstC, tt.giveRef, "dst", "new/f.txt",
				Access{}, Access{}, tt.giveCopyLimit)
			if err != nil {
				t.Fatalf("CopyObject(): %v", err)
			}
			if got.VersionID != tt.wantVersion {
				t.Errorf("CopyObject().VersionID = %q, want %q", got.VersionID, tt.wantVersion)
			}
			if got.ETag != tt.wantETag {
				t.Errorf("CopyObject().ETag = %q, want %q", got.ETag, tt.wantETag)
			}
			if got.Source.Size != tt.giveSize {
				t.Errorf("CopyObject().Source.Size = %d, want %d", got.Source.Size, tt.giveSize)
			}
			if owner := got.Source.Metadata["owner"]; owner != "qa" {
				t.Errorf("CopyObject().Source.Metadata[owner] = %q, want %q", owner, "qa")
			}
			if diff := cmp.Diff(tt.wantSrc, src.log()); diff != "" {
				t.Errorf("CopyObject() source requests mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantDst, dst.log()); diff != "" {
				t.Errorf("CopyObject() destination requests mismatch (-want +got):\n%s", diff)
			}
			for _, s := range dst.sources {
				if s != tt.wantSource {
					t.Errorf("CopyObject() x-amz-copy-source = %q, want %q", s, tt.wantSource)
				}
			}
			if tt.giveCopyLimit > 0 && !slices.Equal(dst.tagging, []string{"team=ops"}) {
				t.Errorf("CopyObject() multipart x-amz-tagging = %q, want %q",
					dst.tagging, []string{"team=ops"})
			}
		})
	}
}
