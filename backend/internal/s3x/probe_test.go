package s3x

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/source"
)

func fakeServerClient(t *testing.T, h http.HandlerFunc) *s3.Client {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	return s3.NewFromConfig(aws.Config{
		Region:      "us-east-1",
		HTTPClient:  srv.Client(),
		Credentials: credentials.NewStaticCredentialsProvider("a", "b", ""),
	}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
		o.UsePathStyle = true
		o.RetryMaxAttempts = 1
	})
}

func probed(fs []source.Feature, id source.FeatureID) (source.Feature, bool) {
	for _, f := range fs {
		if f.ID == id {
			return f, true
		}
	}
	return source.Feature{}, false
}

// Case 4.10: a server that does not implement lifecycle is detected by the
// probe, whatever the matrix says.
func TestProbeAgainstFakeServer(t *testing.T) {
	c := fakeServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case q.Has("lifecycle"):
			w.WriteHeader(http.StatusNotImplemented)
			w.Write([]byte(`<Error><Code>NotImplemented</Code><Message>no lifecycle here</Message></Error>`))
		case q.Has("object-lock"):
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`<Error><Code>ObjectLockConfigurationNotFoundError</Code><Message>none</Message></Error>`))
		case q.Has("policy"):
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`<Error><Code>AccessDenied</Code><Message>denied</Message></Error>`))
		case q.Has("versioning"):
			w.Write([]byte(`<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`))
		case q.Has("uploads"):
			w.Write([]byte(`<ListMultipartUploadsResult><Bucket>b</Bucket></ListMultipartUploadsResult>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	got := Probe(t.Context(), c, "b")
	tests := []struct {
		giveID     source.FeatureID
		wantStatus source.Status
		wantReason source.Reason
	}{
		{source.FeatureLifecycle, source.StatusUnsupported, source.ReasonProbeNotImplemented},
		{source.FeatureObjectLock, source.StatusSupported, ""},
		{source.FeatureVersioning, source.StatusSupported, ""},
		{source.FeatureMultipartUploads, source.StatusSupported, ""},
		// The HEAD with a customer key got a 400.
		{source.FeatureSSEC, source.StatusUnsupported, source.ReasonSSECRefusedByServer},
	}
	for _, tt := range tests {
		f, ok := probed(got, tt.giveID)
		if !ok || f.Status != tt.wantStatus || f.Reason != tt.wantReason || f.Source != source.OriginProbe {
			t.Errorf("Probe() %s = %+v (found %v), want status %v, reason %q, source %v",
				tt.giveID, f, ok, tt.wantStatus, tt.wantReason, source.OriginProbe)
		}
	}
	if f, ok := probed(got, source.FeaturePolicies); ok {
		t.Errorf("Probe() %s = %+v, want no result: access denied is inconclusive",
			source.FeaturePolicies, f)
	}
	order := source.Features()
	for i := 1; i < len(got); i++ {
		if slices.Index(order, got[i-1].ID) > slices.Index(order, got[i].ID) {
			t.Fatalf("Probe() = %v, want features in display order", got)
		}
	}
}

func TestProbeTellsBucketBlockFromServerRefusal(t *testing.T) {
	c := fakeServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.Query().Has("encryption") {
			w.WriteHeader(http.StatusBadRequest) // the HEAD with a customer key
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<ServerSideEncryptionConfiguration><Rule>` +
			`<ApplyServerSideEncryptionByDefault><SSEAlgorithm>AES256</SSEAlgorithm></ApplyServerSideEncryptionByDefault>` +
			`<BlockedEncryptionTypes><EncryptionType>SSE-C</EncryptionType></BlockedEncryptionTypes>` +
			`</Rule></ServerSideEncryptionConfiguration>`))
	})
	matrix := []source.Feature{{ID: source.FeatureSSEC, Status: source.StatusPartial,
		Reason: source.ReasonSSECBlockedByDefault, Source: source.OriginMatrix}}
	f := source.Merge(matrix, Probe(t.Context(), c, "b"))[0]
	want := source.Feature{ID: source.FeatureSSEC, Status: source.StatusDisabled,
		Reason: source.ReasonSSECBlockedByBucket, Source: source.OriginProbe}
	if f.Status != want.Status || f.Reason != want.Reason || f.Source != want.Source {
		t.Errorf("Merge(matrix, Probe()) sseC = %+v, want %+v", f, want)
	}
}
