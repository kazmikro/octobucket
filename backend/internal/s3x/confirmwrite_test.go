package s3x

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/r2"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

func TestEncryptedWritesRequireConfirmationOfPublishedGeneration(t *testing.T) {
	for _, op := range []string{"upload", "copy", "multipart copy", "multipart upload", "folder"} {
		for _, sealed := range []bool{true, false} {
			name := "confirmed"
			if !sealed {
				name = "ignored encryption"
			}
			t.Run(op+"/"+name, func(t *testing.T) {
				ck, err := NewCustomerKey(bytes.Repeat([]byte{1}, CustomerKeySize))
				if err != nil {
					t.Fatal(err)
				}
				acc := Access{Key: &ck}
				var published atomic.Bool
				var verified atomic.Bool
				key := "new"
				if op == "folder" {
					key = "/archive/new/"
				}
				client := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String("https://unit.invalid"),
					UsePathStyle: true, Credentials: aws.AnonymousCredentials{}, RetryMaxAttempts: 1,
					HTTPClient: &http.Client{Transport: redirectTransport(func(r *http.Request) (*http.Response, error) {
						res := &http.Response{StatusCode: 200, Header: make(http.Header)}
						q := r.URL.Query()
						var body string
						if r.Body != nil {
							_, _ = io.Copy(io.Discard, r.Body)
							_ = r.Body.Close()
						}
						switch {
						case r.URL.Path == "/b/old" && r.Method == http.MethodHead:
							res.Header.Set("Content-Length", "4")
							res.Header.Set("ETag", `"original"`)
						case r.URL.Path == "/b/old" && q.Has("tagging"):
							body = "<Tagging><TagSet></TagSet></Tagging>"
						case r.URL.Path != "/b/"+key:
							t.Errorf("unexpected destination %q", r.URL.Path)
						case r.Method == http.MethodPost && q.Has("uploads"):
							body = "<InitiateMultipartUploadResult><UploadId>u</UploadId></InitiateMultipartUploadResult>"
						case q.Has("partNumber"):
							res.Header.Set("ETag", `"part"`)
							body = "<CopyPartResult><ETag>part</ETag></CopyPartResult>"
						case r.Method == http.MethodPut || r.Method == http.MethodPost && q.Has("uploadId"):
							if r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Key") != ck.Base64().Reveal() {
								t.Error("publication missing destination key")
							}
							published.Store(true)
							res.Header.Set("X-Amz-Version-Id", "v1")
							res.Header.Set("ETag", `"written"`)
							if q.Has("uploadId") {
								body = "<CompleteMultipartUploadResult><ETag>written</ETag></CompleteMultipartUploadResult>"
							}
							if r.Header.Get("X-Amz-Copy-Source") != "" {
								body = "<CopyObjectResult><ETag>written</ETag></CopyObjectResult>"
							}
						case r.Method == http.MethodHead:
							if !published.Load() || q.Get("versionId") != "v1" || r.Header.Get("If-Match") != "" ||
								r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Key") != ck.Base64().Reveal() {
								t.Error("verification must address the written generation with its key")
							}
							verified.Store(true)
							res.Header.Set("X-Amz-Version-Id", "v1")
							res.Header.Set("ETag", `"written"`)
							if sealed {
								res.Header.Set("X-Amz-Server-Side-Encryption-Customer-Algorithm", customerKeyAlgorithm)
								res.Header.Set("X-Amz-Server-Side-Encryption-Customer-Key-Md5", aws.ToString(acc.headers().keyMD5))
							}
						default:
							t.Errorf("unexpected %s %s", r.Method, r.URL)
						}
						res.Body = io.NopCloser(strings.NewReader(body))
						return res, nil
					})}})
				switch op {
				case "upload", "multipart upload":
					size := 1
					if op == "multipart upload" {
						size = PartSize + 1
					}
					reader := bytes.NewReader(make([]byte, size))
					_, err = upload(t.Context(), client, nil, "b", key, io.NewSectionReader(reader, 0, int64(size)), nil, source.WriteOptions{CustomerKey: &ck})
				case "folder":
					_, _, err = CreateFolder(t.Context(), client, "b", key, acc)
				default:
					var limit int64
					if op == "multipart copy" {
						limit = 2
					}
					_, err = CopyObject(t.Context(), client, client, ObjectRef{Bucket: "b", Key: "old"}, "b", key, Access{}, acc, limit)
				}
				if !verified.Load() || (err == nil) != sealed || err != nil && rpc.AsError(err).Kind() != rpc.KindProtocol {
					t.Fatalf("verified=%t, sealed=%t, result=%v", verified.Load(), sealed, err)
				}
			})
		}
	}
}

func TestConfirmWriteProvesWrittenObjectAndKey(t *testing.T) {
	const (
		written = "0373f0aa998be2eeba530ae25d4309da"
		other   = "99555051aa61d8e0f38e5de8374ee108"
		sealing = "20000f00c8a06bc8e61295b0c0ef4f9aef56ff54c3fb073078f182695bccfb15"
	)
	ck, err := NewCustomerKey(bytes.Repeat([]byte{1}, CustomerKeySize))
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := NewCustomerKey(bytes.Repeat([]byte{2}, CustomerKeySize))
	if err != nil {
		t.Fatal(err)
	}
	keyMD5 := aws.ToString(Access{Key: &ck}.headers().keyMD5)
	otherMD5 := aws.ToString(Access{Key: &otherKey}.headers().keyMD5)
	tests := []struct {
		name        string
		giveQuirks  s3kind.Quirks
		giveVersion string
		giveETag    string
		headStatus  int
		headETag    string
		headVersion string
		headKeyMD5  string
		// unaddressed: the HEAD asks for the current object, not the version.
		unaddressed bool
		wantOK      bool
	}{
		{name: "same object", giveETag: written, headETag: written, headKeyMD5: keyMD5, wantOK: true},
		{name: "overwritten meanwhile", giveETag: written, headETag: other, headKeyMD5: keyMD5},
		{name: "other key", giveETag: written, headETag: written, headKeyMD5: otherMD5},
		{name: "no key echoed", giveETag: written, headETag: written},
		{name: "gone", giveETag: written, headStatus: 404},
		{
			name: "MinIO sealed ETag", giveQuirks: minio.New().Quirks(), giveETag: written,
			headETag: sealing + written, headKeyMD5: keyMD5, wantOK: true,
		},
		{
			name: "MinIO sealed ETag of another write", giveQuirks: minio.New().Quirks(),
			giveETag: written, headETag: sealing + other, headKeyMD5: keyMD5,
		},
		{
			name: "MinIO sealed ETag, other key", giveQuirks: minio.New().Quirks(),
			giveETag: written, headETag: sealing + written, headKeyMD5: otherMD5,
		},
		{name: "sealed ETag on plain S3", giveETag: written, headETag: sealing + written, headKeyMD5: keyMD5},
		{
			name: "written version", giveVersion: "v1", giveETag: written,
			headETag: written, headVersion: "v1", headKeyMD5: keyMD5, wantOK: true,
		},
		{
			name: "version without ETag", giveVersion: "v1",
			headETag: other, headVersion: "v1", headKeyMD5: keyMD5, wantOK: true,
		},
		{
			name: "another version", giveVersion: "v1", giveETag: written,
			headETag: written, headVersion: "v2", headKeyMD5: keyMD5,
		},
		{name: "neither version nor ETag", giveVersion: "null"},
		{
			name: "R2 version is not addressed", giveQuirks: r2.New().Quirks(), giveVersion: "v1",
			giveETag: written, headETag: written, headKeyMD5: keyMD5, unaddressed: true, wantOK: true,
		},
		{
			name: "R2 overwritten meanwhile", giveQuirks: r2.New().Quirks(), giveVersion: "v1",
			giveETag: written, headETag: other, headKeyMD5: keyMD5, unaddressed: true,
		},
		{
			name: "R2 version without ETag", giveQuirks: r2.New().Quirks(), giveVersion: "v1",
			unaddressed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			heads := 0
			asked := tt.giveVersion
			if tt.unaddressed {
				asked = ""
			}
			c := copyModel(func(r *http.Request, h http.Header) (int, string) {
				heads++
				if r.Method != http.MethodHead || r.URL.Path != "/b/k/" ||
					r.URL.Query().Has("versionId") != (asked != "") || r.URL.Query().Get("versionId") != asked {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				if r.Header.Get("If-Match") != "" ||
					r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Key") != ck.Base64().Reveal() {
					t.Errorf("the check must ask with the key and compare itself: %v", r.Header)
				}
				if tt.headStatus != 0 {
					return tt.headStatus, ""
				}
				h.Set("ETag", `"`+tt.headETag+`"`)
				if tt.headVersion != "" {
					h.Set("X-Amz-Version-Id", tt.headVersion)
				}
				if tt.headKeyMD5 != "" {
					h.Set("X-Amz-Server-Side-Encryption-Customer-Algorithm", customerKeyAlgorithm)
					h.Set("X-Amz-Server-Side-Encryption-Customer-Key-Md5", tt.headKeyMD5)
				}
				return 200, ""
			})
			acc := Access{Key: &ck, quirks: tt.giveQuirks}
			ref := ObjectRef{Bucket: "b", Key: "k/", VersionID: tt.giveVersion}
			_, err := acc.confirmWrite(t.Context(), c, ref, tt.giveETag, -1)
			if tt.wantOK {
				if err != nil {
					t.Fatalf("confirmWrite: %v", err)
				}
				return
			}
			re := rpc.AsError(err)
			if err == nil || re.Kind() != rpc.KindProtocol || re.Data.Detail != DetailWriteUnconfirmed {
				t.Fatalf("confirmWrite = %v, want %s/%s", err, rpc.KindProtocol, DetailWriteUnconfirmed)
			}
			if tt.giveETag == "" && (tt.giveVersion == "null" || tt.unaddressed) && heads != 0 {
				t.Errorf("asked the storage %d times with nothing to compare", heads)
			}
		})
	}
}

// The quirks of the bucket reach the check of every keyed write: a folder,
// an upload and a copy into a MinIO bucket whose HEAD answers sealed ETags.
func TestKeyedWritesConfirmWithProviderQuirks(t *testing.T) {
	const (
		written = "cc083e44dd20e314fdf94e63b4a345e8"
		sealed  = "20000f009375e9f11330fd4b244bd5f32a31faed559b24e17b2c7aa4e2656288" + written
	)
	ck, err := NewCustomerKey(bytes.Repeat([]byte{1}, CustomerKeySize))
	if err != nil {
		t.Fatal(err)
	}
	keyMD5 := aws.ToString(Access{Key: &ck}.headers().keyMD5)
	c := copyModel(func(r *http.Request, h http.Header) (int, string) {
		switch {
		case r.Method == http.MethodHead && r.URL.Path == "/b/src":
			h.Set("ETag", `"source"`)
			h.Set("Content-Length", "3")
		case r.Method == http.MethodHead:
			h.Set("ETag", `"`+sealed+`"`)
			h.Set("X-Amz-Server-Side-Encryption-Customer-Algorithm", customerKeyAlgorithm)
			h.Set("X-Amz-Server-Side-Encryption-Customer-Key-Md5", keyMD5)
		case r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "":
			return 200, "<CopyObjectResult><ETag>" + written + "</ETag></CopyObjectResult>"
		case r.Method == http.MethodPut:
			h.Set("ETag", `"`+written+`"`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		return 200, ""
	})
	o := &objects{c: c, bucket: "b", quirks: minio.New().Quirks()}
	wo := source.WriteOptions{CustomerKey: &ck}
	if _, _, err := o.CreateFolder(t.Context(), "dir", wo); err != nil {
		t.Errorf("CreateFolder: %v", err)
	}
	if _, err := o.Upload(t.Context(), "dir/f/", bytes.NewReader([]byte("abc")), 3, nil, wo); err != nil {
		t.Errorf("Upload: %v", err)
	}
	_, err = copyObject(t.Context(), c, c, ObjectRef{Bucket: "b", Key: "src"}, "b", "dir/c/",
		Access{}, Access{Key: &ck}, 0, copyConditions{quirks: minio.New().Quirks()})
	if err != nil {
		t.Errorf("copyObject: %v", err)
	}
}

// A provider that keeps zero-byte objects without the customer key (R2) has
// such a write confirmed as stored plain; nothing else is accepted that way.
func TestConfirmWriteOfEmptyObjectStoredWithoutKey(t *testing.T) {
	const written, other = "d41d8cd98f00b204e9800998ecf8427e", "99555051aa61d8e0f38e5de8374ee108"
	ck, err := NewCustomerKey(bytes.Repeat([]byte{1}, CustomerKeySize))
	if err != nil {
		t.Fatal(err)
	}
	keyMD5 := aws.ToString(Access{Key: &ck}.headers().keyMD5)
	tests := []struct {
		name           string
		giveQuirks     s3kind.Quirks
		giveSize       int64
		keyedStatus    int
		plainStatus    int
		plainETag      string
		plainLength    string
		plainSSEC      bool
		wantPlainHead  bool
		wantOK         bool
		wantWithoutKey bool
	}{
		{
			name: "R2 empty object", giveQuirks: r2.New().Quirks(), keyedStatus: 400, plainETag: written,
			plainLength: "0", wantPlainHead: true, wantOK: true, wantWithoutKey: true,
		},
		{name: "R2 object with content", giveQuirks: r2.New().Quirks(), giveSize: 5, keyedStatus: 400},
		{name: "R2 unknown size", giveQuirks: r2.New().Quirks(), giveSize: -1, keyedStatus: 400},
		{
			name: "R2 written empty, found with content", giveQuirks: r2.New().Quirks(), keyedStatus: 400,
			plainETag: written, plainLength: "5", wantPlainHead: true,
		},
		{
			name: "R2 written empty, no length", giveQuirks: r2.New().Quirks(), keyedStatus: 400,
			plainETag: written, wantPlainHead: true,
		},
		{
			name: "R2 empty, overwritten meanwhile", giveQuirks: r2.New().Quirks(), keyedStatus: 400,
			plainETag: other, plainLength: "0", wantPlainHead: true,
		},
		{
			name: "R2 empty, plain HEAD shows SSE-C", giveQuirks: r2.New().Quirks(), keyedStatus: 400,
			plainETag: written, plainLength: "0", plainSSEC: true, wantPlainHead: true,
		},
		{
			name: "R2 empty, needs a key without it", giveQuirks: r2.New().Quirks(), keyedStatus: 400,
			plainStatus: 400, wantPlainHead: true,
		},
		{name: "R2 empty, keyed HEAD gone", giveQuirks: r2.New().Quirks(), keyedStatus: 404},
		{name: "R2 empty, encrypted after all", giveQuirks: r2.New().Quirks(), wantOK: true},
		{name: "plain S3 empty object must echo the key", keyedStatus: 400},
		{name: "plain S3 empty object with the key", wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plainHeads := 0
			c := copyModel(func(r *http.Request, h http.Header) (int, string) {
				if r.Method != http.MethodHead || r.URL.Path != "/b/dir/" || r.URL.Query().Has("versionId") {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				if r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Key") == "" {
					plainHeads++
					if tt.plainStatus != 0 {
						return tt.plainStatus, ""
					}
					h.Set("ETag", `"`+tt.plainETag+`"`)
					if tt.plainLength != "" {
						h.Set("Content-Length", tt.plainLength)
					}
					if tt.plainSSEC {
						h.Set("X-Amz-Server-Side-Encryption-Customer-Algorithm", customerKeyAlgorithm)
					}
					return 200, ""
				}
				if tt.keyedStatus != 0 {
					return tt.keyedStatus, ""
				}
				h.Set("ETag", `"`+written+`"`)
				h.Set("Content-Length", "0")
				h.Set("X-Amz-Server-Side-Encryption-Customer-Algorithm", customerKeyAlgorithm)
				h.Set("X-Amz-Server-Side-Encryption-Customer-Key-Md5", keyMD5)
				return 200, ""
			})
			acc := Access{Key: &ck, quirks: tt.giveQuirks}
			ref := ObjectRef{Bucket: "b", Key: "dir/", VersionID: "v1"}
			if tt.giveQuirks == nil {
				ref.VersionID = ""
			}
			withoutKey, err := acc.confirmWrite(t.Context(), c, ref, written, tt.giveSize)
			if (plainHeads > 0) != tt.wantPlainHead {
				t.Errorf("asked without the key %d times, want %t", plainHeads, tt.wantPlainHead)
			}
			if tt.wantOK {
				if err != nil || withoutKey != tt.wantWithoutKey {
					t.Fatalf("confirmWrite = %t, %v, want %t", withoutKey, err, tt.wantWithoutKey)
				}
				return
			}
			re := rpc.AsError(err)
			if err == nil || re.Kind() != rpc.KindProtocol || re.Data.Detail != DetailWriteUnconfirmed {
				t.Fatalf("confirmWrite = %t, %v, want %s/%s", withoutKey, err, rpc.KindProtocol,
					DetailWriteUnconfirmed)
			}
		})
	}
}

// The writes report what the confirmation found: a folder marker, an empty
// upload and a copy of an empty object to R2 are stored plain.
func TestEmptyKeyedWritesReportStoredWithoutKey(t *testing.T) {
	const written = "d41d8cd98f00b204e9800998ecf8427e"
	ck, err := NewCustomerKey(bytes.Repeat([]byte{1}, CustomerKeySize))
	if err != nil {
		t.Fatal(err)
	}
	c := copyModel(func(r *http.Request, h http.Header) (int, string) {
		keyed := r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Key") != ""
		switch {
		case r.Method == http.MethodHead && r.URL.Path == "/b/src/":
			h.Set("ETag", `"`+written+`"`)
			h.Set("Content-Length", "0")
		case r.Method == http.MethodHead && keyed:
			return 400, ""
		case r.Method == http.MethodHead:
			h.Set("ETag", `"`+written+`"`)
			h.Set("Content-Length", "0")
		case r.Method == http.MethodGet && r.URL.Query().Has("tagging"):
			return 200, "<Tagging><TagSet/></Tagging>"
		case r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "":
			return 200, "<CopyObjectResult><ETag>" + written + "</ETag></CopyObjectResult>"
		case r.Method == http.MethodPut:
			h.Set("ETag", `"`+written+`"`)
			h.Set("X-Amz-Version-Id", "unaddressable")
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		return 200, ""
	})
	o := &objects{c: c, bucket: "b", quirks: r2.New().Quirks()}
	wo := source.WriteOptions{CustomerKey: &ck}
	if _, w, err := o.CreateFolder(t.Context(), "dir", wo); err != nil || !w.WithoutKey {
		t.Errorf("CreateFolder = %+v, %v, want stored without the key", w, err)
	}
	if w, err := o.Upload(t.Context(), "empty", bytes.NewReader(nil), 0, nil, wo); err != nil || !w.WithoutKey {
		t.Errorf("Upload(0 bytes) = %+v, %v, want stored without the key", w, err)
	}
	for _, ifAbsent := range []bool{false, true} {
		got, err := copyObject(t.Context(), c, c, ObjectRef{Bucket: "b", Key: "src/"}, "b", "dst/",
			Access{}, Access{Key: &ck}, 0, copyConditions{ifAbsent: ifAbsent, quirks: r2.New().Quirks()})
		if err != nil || !got.WithoutKey {
			t.Errorf("copyObject(ifAbsent %t) = %+v, %v, want stored without the key", ifAbsent, got, err)
		}
	}
	if _, err := o.Upload(t.Context(), "full", bytes.NewReader([]byte("abc")), 3, nil, wo); err == nil {
		t.Error("Upload(3 bytes) the key cannot read was accepted")
	}
}
