package s3x

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/b2"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// Where the provider's profile says it cannot empty a bucket by rules, the
// guard does not ask the server at all, and bucket.info does not report
// the emptying; where it can, a failing read is still the guard's business.
func TestWriteGuardFollowsTheProfile(t *testing.T) {
	tests := []struct {
		provider     string
		wantCanEmpty bool
	}{
		{provider: minio.ID, wantCanEmpty: true},
		{provider: b2.ID, wantCanEmpty: false},
	}
	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			srv := &lifecycleServer{failStatus: http.StatusInternalServerError, failCode: "InternalError"}
			hs := httptest.NewServer(srv)
			t.Cleanup(hs.Close)
			reg := testRegistry(t)
			m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
			if err != nil {
				t.Fatalf("conn.Open(): %v", err)
			}
			if err := reg.Start(source.Env{Conns: m}); err != nil {
				t.Fatalf("Start(): %v", err)
			}
			rt, _ := reg.Runtime(s3kind.KindID)
			r, ok := rt.(Runtime)
			if !ok {
				t.Fatalf("Runtime(%s) = %T, want the S3 runtime", s3kind.KindID, rt)
			}
			secret := "s"
			c, err := m.Create(t.Context(), conn.Input{Name: "a", Provider: tt.provider,
				Settings: json.RawMessage(fmt.Sprintf(
					`{"endpoint":%q,"region":"us-west-001","accessKeyId":"AK"}`, hs.URL)),
				Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}})
			if err != nil {
				t.Fatalf("Create(): %v", err)
			}
			if got, err := r.clients.EmptiesByRules(c.ID); err != nil || got != tt.wantCanEmpty {
				t.Errorf("EmptiesByRules() = %v, %v; want %v", got, err, tt.wantCanEmpty)
			}
			b, err := r.Buckets(t.Context(), c.ID)
			if err != nil {
				t.Fatalf("Buckets(): %v", err)
			}
			objs, err := b.Objects(t.Context(), "b")
			if err != nil {
				t.Fatalf("Objects(): %v", err)
			}
			err = source.CheckWrites(t.Context(), objs)
			if tt.wantCanEmpty != (err != nil) {
				t.Errorf("CheckWrites() = %v, want an error: %v", err, tt.wantCanEmpty)
			}
			if !tt.wantCanEmpty && srv.readCount() != 0 {
				t.Errorf("CheckWrites() read the rules %d times, want none", srv.readCount())
			}
			client, err := r.clients.ForBucket(t.Context(), c.ID, "b")
			if err != nil {
				t.Fatalf("ForBucket(): %v", err)
			}
			reads := srv.readCount()
			info, err := r.bucketInfo(t.Context(), client, bucketRef{ConnID: c.ID, Bucket: "b"})
			if err != nil {
				t.Fatalf("bucketInfo(): %v", err)
			}
			if got := slices.Contains(info.Unreadable, InfoEmptying); got != tt.wantCanEmpty {
				t.Errorf("bucketInfo() unreadable = %v, want emptying listed: %v",
					info.Unreadable, tt.wantCanEmpty)
			}
			if !tt.wantCanEmpty && srv.readCount() != reads {
				t.Errorf("bucketInfo() read the rules, want no request")
			}
		})
	}
}
