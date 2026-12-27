package s3x

import (
	"net/http"
	"testing"

	awsprovider "octobucket/backend/internal/provider/aws"
	"octobucket/backend/internal/provider/custom"
	"octobucket/backend/internal/provider/hetzner"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/r2"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

func TestCopyIfAbsentUsesDestinationCondition(t *testing.T) {
	tests := []struct {
		provider  s3kind.Provider
		header    string
		multipart bool
	}{
		{awsprovider.New(), "If-None-Match", false},
		{r2.New(), "cf-copy-destination-if-none-match", false},
		{minio.New(), "If-None-Match", true},
		{custom.New(), "", false},
	}
	for _, tt := range tests {
		t.Run(tt.provider.ID(), func(t *testing.T) {
			var published, copiedPart, aborted bool
			c := copyModel(func(r *http.Request, h http.Header) (int, string) {
				q := r.URL.Query()
				switch {
				case r.Method == http.MethodHead:
					h.Set("ETag", `"original"`)
					h.Set("Content-Length", "4")
					return 200, ""
				case r.Method == http.MethodGet && q.Has("tagging"):
					return 200, "<Tagging><TagSet/></Tagging>"
				case r.Method == http.MethodPost && q.Has("uploads"):
					return 200, "<InitiateMultipartUploadResult><UploadId>u</UploadId></InitiateMultipartUploadResult>"
				case r.Method == http.MethodPut && q.Has("partNumber"):
					copiedPart = true
					if r.Header.Get("X-Amz-Copy-Source-Range") != "" || r.Header.Get("X-Amz-Copy-Source-If-Match") != `"original"` {
						t.Errorf("expected the whole source with its original ETag: %v", r.Header)
					}
					return 200, "<CopyPartResult><ETag>part</ETag></CopyPartResult>"
				case r.Method == http.MethodDelete && q.Has("uploadId"):
					aborted = true
					return 204, ""
				case r.Method == http.MethodPut || r.Method == http.MethodPost && q.Has("uploadId"):
					published = true
					if r.URL.Path != "/bucket/dest" || r.Header.Get(tt.header) != "*" {
						t.Errorf("unguarded publication: %s %s %v", r.Method, r.URL, r.Header)
					}
					return 412, "<Error><Code>PreconditionFailed</Code></Error>"
				default:
					t.Fatalf("unexpected request %s %s", r.Method, r.URL)
					return 500, ""
				}
			})
			_, err := copyObject(t.Context(), c, c, ObjectRef{Bucket: "bucket", Key: "src"}, "bucket", "dest", Access{}, Access{}, 0, copyConditions{ifAbsent: true, quirks: tt.provider.Quirks()})
			wantKind := rpc.KindConflict
			if tt.header == "" {
				wantKind = rpc.KindNotImplemented
			}
			if err == nil || rpc.AsError(err).Kind() != wantKind || published != (tt.header != "") || copiedPart != tt.multipart || aborted != tt.multipart {
				t.Fatalf("publication=%t, part=%t, abort=%t, error=%v", published, copiedPart, aborted, err)
			}
		})
	}
}

// An empty source (a folder marker) is copied on the condition that the
// destination is absent with a conditional PutObject where CopyObject has no
// condition: MinIO refuses the multipart upload to a key ending in "/".
func TestCopyIfAbsentWritesEmptySourceAnew(t *testing.T) {
	tests := []struct {
		name             string
		giveProvider     s3kind.Provider
		giveVersioning   string
		giveSrcVersion   string
		giveExists       bool
		giveSourceChange bool
		wantKind         string
		wantPut          bool
		wantCopy         bool
	}{
		{name: "MinIO", giveProvider: minio.New(), wantPut: true},
		{name: "MinIO, versioned source", giveProvider: minio.New(), giveSrcVersion: "v7", wantPut: true},
		{name: "MinIO, existing destination", giveProvider: minio.New(), giveExists: true, wantKind: rpc.KindConflict, wantPut: true},
		{name: "MinIO, source changed", giveProvider: minio.New(), giveSourceChange: true, wantKind: rpc.KindConflict},
		{name: "Hetzner, unversioned", giveProvider: hetzner.New(), wantPut: true},
		{name: "Hetzner, versioned", giveProvider: hetzner.New(), giveVersioning: "Enabled", wantKind: rpc.KindNotImplemented},
		{name: "no conditions", giveProvider: custom.New(), wantKind: rpc.KindNotImplemented},
		{name: "AWS copies with its header", giveProvider: awsprovider.New(), wantCopy: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var heads int
			var put, copied bool
			c := copyModel(func(r *http.Request, h http.Header) (int, string) {
				q := r.URL.Query()
				switch {
				case r.Method == http.MethodHead && r.URL.Path == "/src/dir/sub/":
					heads++
					if heads > 1 && q.Get("versionId") != tt.giveSrcVersion {
						t.Errorf("the source is examined again without its version: %s", r.URL)
					}
					h.Set("ETag", `"e1"`)
					if tt.giveSourceChange && heads > 1 {
						h.Set("ETag", `"e2"`)
					}
					if tt.giveSrcVersion != "" {
						h.Set("X-Amz-Version-Id", tt.giveSrcVersion)
					}
					h.Set("Content-Length", "0")
					h.Set("Content-Type", "application/x-directory")
					h.Set("Cache-Control", "no-cache")
					h.Set("X-Amz-Meta-Owner", "ann")
					h.Set("X-Amz-Storage-Class", "REDUCED_REDUNDANCY")
					return 200, ""
				case r.Method == http.MethodGet && r.URL.Path == "/src/dir/sub/" && q.Has("tagging"):
					if q.Get("versionId") != tt.giveSrcVersion {
						t.Errorf("tags read without the source's version: %s", r.URL)
					}
					return 200, "<Tagging><TagSet><Tag><Key>team</Key><Value>ops</Value></Tag></TagSet></Tagging>"
				case r.Method == http.MethodGet && r.URL.Path == "/dst" && q.Has("versioning"):
					return 200, "<VersioningConfiguration><Status>" + tt.giveVersioning + "</Status></VersioningConfiguration>"
				case r.Method == http.MethodPut && r.URL.Path == "/dst/dir/sub/" && r.Header.Get("X-Amz-Copy-Source") != "":
					copied = true
					if r.Header.Get("If-None-Match") != "*" {
						t.Errorf("unguarded copy: %v", r.Header)
					}
					return 200, "<CopyObjectResult><ETag>w</ETag></CopyObjectResult>"
				case r.Method == http.MethodPut && r.URL.Path == "/dst/dir/sub/":
					put = true
					for name, want := range map[string]string{
						"If-None-Match":       "*",
						"Content-Type":        "application/x-directory",
						"Cache-Control":       "no-cache",
						"X-Amz-Meta-Owner":    "ann",
						"X-Amz-Storage-Class": "REDUCED_REDUNDANCY",
						"X-Amz-Tagging":       "team=ops",
					} {
						if got := r.Header.Get(name); got != want {
							t.Errorf("%s = %q, want %q", name, got, want)
						}
					}
					if r.ContentLength > 0 {
						t.Errorf("the copy of an empty object has %d bytes", r.ContentLength)
					}
					if tt.giveExists {
						return 412, "<Error><Code>PreconditionFailed</Code></Error>"
					}
					h.Set("ETag", `"w"`)
					return 200, ""
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					return 500, ""
				}
			})
			got, err := copyObject(t.Context(), c, c, ObjectRef{Bucket: "src", Key: "dir/sub/"}, "dst", "dir/sub/",
				Access{}, Access{}, 0, copyConditions{ifAbsent: true, quirks: tt.giveProvider.Quirks()})
			if put != tt.wantPut || copied != tt.wantCopy {
				t.Errorf("put=%t copy=%t, want %t, %t", put, copied, tt.wantPut, tt.wantCopy)
			}
			if tt.wantKind != "" {
				if err == nil || rpc.AsError(err).Kind() != tt.wantKind {
					t.Fatalf("copyObject = %v, want %s", err, tt.wantKind)
				}
				return
			}
			if err != nil {
				t.Fatalf("copyObject: %v", err)
			}
			if got.ETag != "w" || got.Source.ETag != "e1" || got.Source.VersionID != tt.giveSrcVersion {
				t.Errorf("copied %+v, want the written ETag and the examined source", got)
			}
		})
	}
}

func TestUploadConditionRespectsBucketVersioning(t *testing.T) {
	for _, status := range []string{"", "Enabled", "Suspended"} {
		t.Run("versioning="+status, func(t *testing.T) {
			client := copyModel(func(r *http.Request, _ http.Header) (int, string) {
				if r.Method != http.MethodGet || r.URL.Path != "/target" || !r.URL.Query().Has("versioning") {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				}
				return 200, "<VersioningConfiguration><Status>" + status + "</Status></VersioningConfiguration>"
			})
			o := objects{c: client, bucket: "target", quirks: hetzner.New().Quirks()}
			err := o.CheckUploadIfAbsent(t.Context(), 1)
			if (err == nil) != (status == "") {
				t.Errorf("conditional Put, status %q: %v", status, err)
			}
			if err := o.CheckUploadIfAbsent(t.Context(), PartSize+1); err == nil {
				t.Error("unexpected conditional multipart support")
			}
		})
	}
}
