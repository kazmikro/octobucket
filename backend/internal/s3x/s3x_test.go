package s3x

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

func TestCheckBucketName(t *testing.T) {
	err := CheckBucketName(s3kind.Default{}, "My_Bucket")
	e := rpc.AsError(err)
	if e.Kind() != rpc.KindValidation {
		t.Errorf("CheckBucketName(My_Bucket) kind = %s, want %s (err %v)",
			e.Kind(), rpc.KindValidation, err)
	}
	if e.Data.Detail != s3kind.BucketNameChars {
		t.Errorf("CheckBucketName(My_Bucket) detail = %q, want %q",
			e.Data.Detail, s3kind.BucketNameChars)
	}
	if e.Data.Field != "name" {
		t.Errorf("CheckBucketName(My_Bucket) field = %q, want %q", e.Data.Field, "name")
	}
	if err := CheckBucketName(s3kind.Default{}, "my-bucket"); err != nil {
		t.Errorf("CheckBucketName(my-bucket) = %v, want nil", err)
	}
}

func apiErr(code string, status int) error {
	resp := &smithyhttp.Response{Response: &http.Response{StatusCode: status}}
	return &awshttp.ResponseError{
		ResponseError: &smithyhttp.ResponseError{
			Response: resp,
			Err:      &smithy.GenericAPIError{Code: code, Message: "msg " + code},
		},
	}
}

func TestMapError(t *testing.T) {
	refused := fmt.Errorf("wrap: %w", &net.OpError{Op: "dial", Err: errors.New("connection refused")})
	tests := []struct {
		name     string
		giveErr  error
		wantKind string
	}{
		{"invalid key", apiErr("InvalidAccessKeyId", 403), rpc.KindAuth},
		{"bad signature", apiErr("SignatureDoesNotMatch", 403), rpc.KindAuth},
		{"access denied", apiErr("AccessDenied", 403), rpc.KindAccessDenied},
		{"no bucket", apiErr("NoSuchBucket", 404), rpc.KindNotFound},
		{"bucket not empty", apiErr("BucketNotEmpty", 409), rpc.KindConflict},
		{"already owned", apiErr("BucketAlreadyOwnedByYou", 409), rpc.KindConflict},
		{"not implemented", apiErr("NotImplemented", 501), rpc.KindNotImplemented},
		{"forbidden", apiErr("Forbidden", 403), rpc.KindAccessDenied},
		{"unknown code, 403", apiErr("SomethingOdd", 403), rpc.KindAccessDenied},
		{"unknown code, 404", apiErr("SomethingOdd", 404), rpc.KindNotFound},
		{"unknown code, 500", apiErr("SomethingOdd", 500), rpc.KindInternal},
		{"connection refused", refused, rpc.KindNetwork},
		{"dns", &net.DNSError{Err: "no such host", Name: "x"}, rpc.KindNetwork},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var re *rpc.Error
			if got := MapError(tt.giveErr); !errors.As(got, &re) || re.Kind() != tt.wantKind {
				t.Errorf("MapError(%v) = %v, want kind %s", tt.giveErr, got, tt.wantKind)
			}
		})
	}
}

func TestMapErrorNamesAMissingBucket(t *testing.T) {
	tests := []struct {
		name       string
		giveErr    error
		wantDetail string
	}{
		{"no bucket", apiErr("NoSuchBucket", 404), DetailBucketNotFound},
		{"no key", apiErr("NoSuchKey", 404), "NoSuchKey"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if e := rpc.AsError(MapError(tt.giveErr)); e.Data.Detail != tt.wantDetail {
				t.Errorf("MapError(%v) detail = %q, want %q", tt.giveErr, e.Data.Detail, tt.wantDetail)
			}
		})
	}
}

func TestMapErrorPassesNilAndCancellation(t *testing.T) {
	if got := MapError(nil); got != nil {
		t.Errorf("MapError(nil) = %v, want nil", got)
	}
	canceled := fmt.Errorf("x: %w", context.Canceled)
	if got := MapError(canceled); !errors.Is(got, context.Canceled) {
		t.Errorf("MapError(%v) = %v, want context.Canceled", canceled, got)
	}
}

func TestLeadingMarkersAndDeletedAggregation(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := func(id string, age int) Version {
		return Version{Key: "k", VersionID: id, IsDeleteMarker: true, LastModified: t0.Add(-time.Duration(age) * time.Hour)}
	}
	d := func(id string, age int, size int64) Version {
		return Version{Key: "k", VersionID: id, Size: size, LastModified: t0.Add(-time.Duration(age) * time.Hour)}
	}
	ids := func(vs []Version) []string {
		var out []string
		for _, v := range vs {
			out = append(out, v.VersionID)
		}
		return out
	}
	// AWS stacks markers on repeated deletes: both must be removed by a restore.
	hist := []Version{m("m2", 0), m("m1", 1), d("v3", 2, 30), m("m0", 3), d("v1", 4, 10)}
	top, hasData := leadingMarkers(hist)
	if diff := cmp.Diff([]string{"m2", "m1"}, ids(top)); diff != "" {
		t.Errorf("leadingMarkers(hist) mismatch (-want +got):\n%s", diff)
	}
	if !hasData {
		t.Error("leadingMarkers(hist) hasData = false, want true")
	}
	if top, hasData := leadingMarkers([]Version{m("a", 0), m("b", 1)}); len(top) != 2 || hasData {
		t.Errorf("leadingMarkers(markers only) = %d markers, hasData %v; want 2, false",
			len(top), hasData)
	}
	if top, hasData := leadingMarkers([]Version{d("v", 0, 1), m("x", 1)}); len(top) != 0 || !hasData {
		t.Errorf("leadingMarkers(live key) = %d markers, hasData %v; want 0, true",
			len(top), hasData)
	}

	agg := &keyAgg{key: "k"}
	for _, v := range hist {
		agg.add(v)
	}
	if !agg.deleted {
		t.Error("keyAgg(hist).deleted = false, want true")
	}
	if agg.d.Markers != 2 {
		t.Errorf("keyAgg(hist).d.Markers = %d, want 2", agg.d.Markers)
	}
	if agg.versionCount != 2 {
		t.Errorf("keyAgg(hist).versionCount = %d, want 2", agg.versionCount)
	}
	if agg.d.LastVersionID != "v3" {
		t.Errorf("keyAgg(hist).d.LastVersionID = %q, want %q", agg.d.LastVersionID, "v3")
	}
	if agg.d.LastSize != 30 {
		t.Errorf("keyAgg(hist).d.LastSize = %d, want 30", agg.d.LastSize)
	}
	if !agg.d.DeletedAt.Equal(t0) {
		t.Errorf("keyAgg(hist).d.DeletedAt = %v, want %v", agg.d.DeletedAt, t0)
	}
	live := &keyAgg{key: "k"}
	for _, v := range []Version{d("v2", 0, 2), m("m", 1), d("v1", 2, 1)} {
		live.add(v)
	}
	if live.deleted {
		t.Error("keyAgg(live).deleted = true, want false")
	}
	if live.d.Markers != 0 {
		t.Errorf("keyAgg(live).d.Markers = %d, want 0", live.d.Markers)
	}
	if live.versionCount != 2 {
		t.Errorf("keyAgg(live).versionCount = %d, want 2", live.versionCount)
	}
}

// A key with only delete markers left is listed as one that cannot be
// restored, so the client does not offer it.
func TestListDeletedMarksKeysWithoutVersions(t *testing.T) {
	const page = `<?xml version="1.0" encoding="UTF-8"?>
<ListVersionsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <IsTruncated>false</IsTruncated>
  <DeleteMarker><Key>a.txt</Key><VersionId>m1</VersionId><IsLatest>true</IsLatest>` +
		`<LastModified>2026-01-02T00:00:00.000Z</LastModified></DeleteMarker>
  <Version><Key>a.txt</Key><VersionId>v1</VersionId><IsLatest>false</IsLatest>` +
		`<LastModified>2026-01-01T00:00:00.000Z</LastModified><Size>3</Size></Version>
  <DeleteMarker><Key>ghost.txt</Key><VersionId>m2</VersionId><IsLatest>true</IsLatest>` +
		`<LastModified>2026-01-02T00:00:00.000Z</LastModified></DeleteMarker>
</ListVersionsResult>`
	f := &fakeS3{script: []http.HandlerFunc{func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, page)
	}}}
	got, err := ListDeleted(t.Context(), newFakeClient(t, f), "b", "", "", 0)
	if err != nil {
		t.Fatalf("ListDeleted(): %v", err)
	}
	want := map[string]string{"a.txt": "", "ghost.txt": SkipNoVersions}
	if len(got.Items) != len(want) {
		t.Fatalf("ListDeleted() = %+v, want %d keys", got.Items, len(want))
	}
	for _, d := range got.Items {
		if d.RestoreBlocked != want[d.Key] {
			t.Errorf("ListDeleted() %s restoreBlocked = %q, want %q", d.Key, d.RestoreBlocked, want[d.Key])
		}
	}
}

func TestVersionTokenRoundTrip(t *testing.T) {
	tok := versionToken{Key: "hot[minio_cache:v2,return:]", VersionID: "abc"}
	got, err := decodeToken(encodeToken(tok))
	if err != nil {
		t.Fatalf("decodeToken(encodeToken(%+v)): %v", tok, err)
	}
	if got != tok {
		t.Errorf("decodeToken(encodeToken(%+v)) = %+v, want the same", tok, got)
	}
	var re *rpc.Error
	if _, err := decodeToken("%%%"); !errors.As(err, &re) || re.Kind() != rpc.KindInvalidParams {
		t.Errorf("decodeToken(%%%%%%) = %v, want kind %s", err, rpc.KindInvalidParams)
	}
}

func TestMapErrorReplacesTheSDKPlaceholder(t *testing.T) {
	withMessage := func(code, msg string, status int) error {
		resp := &smithyhttp.Response{Response: &http.Response{StatusCode: status}}
		return &awshttp.ResponseError{ResponseError: &smithyhttp.ResponseError{
			Response: resp, Err: &smithy.GenericAPIError{Code: code, Message: msg},
		}}
	}
	tests := []struct {
		name    string
		giveErr error
		wantMsg string
	}{
		{"empty message", withMessage("AccessDenied", "", 403), "AccessDenied"},
		{"placeholder message", withMessage("AccessDenied", "UnknownError", 403), "AccessDenied"},
		{"unreadable answer", withMessage("UnknownError", "UnknownError", 403), "UnknownError (HTTP 403)"},
		{"real message", withMessage("AccessDenied", "Access Denied", 403), "Access Denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rpc.AsError(MapError(tt.giveErr)).Message; got != tt.wantMsg {
				t.Errorf("MapError(%v) message = %q, want %q", tt.giveErr, got, tt.wantMsg)
			}
		})
	}
}
