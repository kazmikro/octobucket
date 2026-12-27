package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/s3kind"
)

// emptyingServer is an S3 server whose bucket "emptied" has the emptying
// rule and whose other buckets have none.
type emptyingServer struct {
	mu    sync.Mutex
	reads int
}

func (s *emptyingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case q.Has("location"):
		fmt.Fprint(w, `<LocationConstraint/>`)
	case q.Has("lifecycle") && r.URL.Path == "/emptied":
		s.mu.Lock()
		s.reads++
		s.mu.Unlock()
		fmt.Fprint(w, `<LifecycleConfiguration><Rule><ID>octobucket-empty-2026-11-19</ID>`+
			`<Status>Enabled</Status><Filter><Prefix></Prefix></Filter>`+
			`<Expiration><Days>1</Days></Expiration></Rule></LifecycleConfiguration>`)
	case q.Has("lifecycle"):
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `<Error><Code>NoSuchLifecycleConfiguration</Code></Error>`)
	default:
		w.WriteHeader(http.StatusNotImplemented)
		fmt.Fprint(w, `<Error><Code>NotImplemented</Code></Error>`)
	}
}

// copy.check asks the destination bucket whether it takes writes, as
// copy.start does: paste, Move To… and drops into a bucket being emptied
// are refused before the dialog offers to start them.
func TestCheckCopyAsksTheDestinationWriteGuard(t *testing.T) {
	srv := &emptyingServer{}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	a := newConnApp(t)
	secret := "secret"
	c, err := a.conns.Create(t.Context(), conn.Input{Name: "s3", Provider: minio.ID,
		Settings: json.RawMessage(fmt.Sprintf(
			`{"endpoint":%q,"accessKeyId":"AK","pathStyle":true}`, hs.URL)),
		Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(s3): %v", err)
	}
	params := func(dest string) copyParams {
		return copyParams{bucketRef: bucketRef{ConnID: c.ID, Bucket: "src"}, Prefix: "a/",
			Keys: []string{"a/x"}, DestBucket: dest, DestPrefix: "b/", Mode: objcopy.ModeCopy}
	}
	got, err := a.checkCopy(t.Context(), params("emptied"))
	if err != nil || got.Field != "destBucket" || got.Reason != "bucketEmptying" ||
		got.Params["since"] != "2026-11-19" {
		t.Errorf("checkCopy(into emptied) = %+v, %v; want destBucket/bucketEmptying since 2026-11-19",
			got, err)
	}
	if got, err := a.checkCopy(t.Context(), params("plain")); err != nil || got.Reason != "" {
		t.Errorf("checkCopy(into plain) = %+v, %v; want no problem", got, err)
	}
}
