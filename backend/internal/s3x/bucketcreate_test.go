package s3x

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// createSite is an account with at most the bucket "bkt": before is its
// creation date when it exists before the create (zero: it does not),
// unlisted hides it from listings before the create (a listing that lags),
// create answers the create, lock tells whether Object Lock shows enabled;
// the clock of the site is behind by lag.
type createSite struct {
	lag      time.Duration
	before   time.Time
	unlisted bool
	create   http.HandlerFunc
	lock     bool
	listErr  http.HandlerFunc

	mu      sync.Mutex
	created time.Time
	methods []string
}

func (s *createSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.methods = append(s.methods, r.Method)
	now := time.Now().UTC().Add(-s.lag)
	w.Header().Set("Date", now.Format(http.TimeFormat))
	switch {
	case r.Method == http.MethodPut:
		if s.create != nil {
			s.create(w, r)
			return
		}
		if s.before.IsZero() && s.created.IsZero() {
			s.created = now
		}
	case r.URL.Query().Has("object-lock"):
		if !s.lock {
			apiError(http.StatusNotFound, "ObjectLockConfigurationNotFoundError", "none")(w, r)
			return
		}
		_, _ = io.WriteString(w, `<ObjectLockConfiguration><ObjectLockEnabled>Enabled</ObjectLockEnabled></ObjectLockConfiguration>`)
	case s.listErr != nil:
		s.listErr(w, r)
	default:
		var b strings.Builder
		b.WriteString(`<ListAllMyBucketsResult><Buckets>`)
		at := s.created
		if !s.before.IsZero() && (!s.unlisted || slices.Contains(s.methods, http.MethodPut)) {
			at = s.before
		}
		if !at.IsZero() {
			fmt.Fprintf(&b, `<Bucket><Name>bkt</Name><CreationDate>%s</CreationDate></Bucket>`,
				at.Format(time.RFC3339))
		}
		b.WriteString(`</Buckets></ListAllMyBucketsResult>`)
		_, _ = io.WriteString(w, b.String())
	}
}

// A create is reported as done only when the bucket is the one asked for:
// not one the account had already (which S3 in us-east-1 answers with 200),
// and with Object Lock where it was asked for. The bucket that was there is
// not touched.
func TestCreateBucketChecksTheResult(t *testing.T) {
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name       string
		giveSite   *createSite
		giveLock   bool
		wantDetail string // "" for success
		wantPut    bool
	}{
		{name: "new", giveSite: &createSite{}, wantPut: true},
		{name: "new, by a clock an hour behind", giveSite: &createSite{lag: time.Hour}, wantPut: true},
		{name: "new with Object Lock", giveSite: &createSite{lock: true}, giveLock: true, wantPut: true},
		{name: "listed already", giveSite: &createSite{before: old}, wantDetail: DetailBucketExists},
		{name: "answered 200 for one the account had", giveSite: &createSite{before: old, unlisted: true},
			wantDetail: DetailBucketExists, wantPut: true},
		{name: "answered owned", giveSite: &createSite{
			create: apiError(http.StatusConflict, "BucketAlreadyOwnedByYou", "yours")},
			wantDetail: DetailBucketExists, wantPut: true},
		{name: "Object Lock asked but not shown", giveSite: &createSite{}, giveLock: true,
			wantDetail: DetailBucketLockUnconfirmed, wantPut: true},
		{name: "listing not allowed", giveSite: &createSite{
			listErr: apiError(http.StatusForbidden, "AccessDenied", "no")}, wantPut: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newServerClient(t, tt.giveSite)
			q := s3kind.QuirksOf(testRegistry(t), minio.ID)
			err := CreateBucket(t.Context(), c, q, NewBucket{Name: "bkt", ObjectLock: tt.giveLock})
			if tt.wantDetail == "" {
				if err != nil {
					t.Errorf("CreateBucket() = %v, want nil", err)
				}
			} else if e := rpc.AsError(err); e.Kind() != rpc.KindConflict || e.Data.Detail != tt.wantDetail {
				t.Errorf("CreateBucket() = %v, want conflict %s", err, tt.wantDetail)
			}
			if got := slices.Contains(tt.giveSite.methods, http.MethodPut); got != tt.wantPut {
				t.Errorf("CreateBucket() sent a create = %v, want %v (requests %v)", got, tt.wantPut,
					tt.giveSite.methods)
			}
			for _, m := range tt.giveSite.methods {
				if m == http.MethodDelete {
					t.Errorf("CreateBucket() sent a DELETE (requests %v), want the bucket left alone",
						tt.giveSite.methods)
				}
			}
		})
	}
}
