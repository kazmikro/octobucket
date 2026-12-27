package s3x

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rpc"
)

// lockedVersion answers a refused delete and then the questions about the
// lock of the version: its retention (mode "" for none), its legal hold,
// and a HEAD, which is refused as for an SSE-C version read without its
// key. probe, when not 0, is the status every lock question gets instead.
func lockedVersion(mode, hold string, probe int) http.HandlerFunc {
	fail := func(w http.ResponseWriter, status int, code string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `<?xml version="1.0"?><Error><Code>%s</Code></Error>`, code)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodDelete:
			fail(w, http.StatusForbidden, "AccessDenied")
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusBadRequest)
		case probe != 0:
			fail(w, probe, strings.ReplaceAll(http.StatusText(probe), " ", ""))
		case q.Has("retention") && mode == "":
			fail(w, http.StatusNotFound, "NoSuchObjectLockConfiguration")
		case q.Has("retention"):
			fmt.Fprintf(w, `<?xml version="1.0"?><Retention><Mode>%s</Mode>`+
				`<RetainUntilDate>%s</RetainUntilDate></Retention>`,
				mode, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		case q.Has("legal-hold"):
			fmt.Fprintf(w, `<?xml version="1.0"?><LegalHold><Status>%s</Status></LegalHold>`, hold)
		default:
			w.WriteHeader(http.StatusNotImplemented)
		}
	}
}

// A refused delete names why the version is locked: the client offers a
// bypass for GOVERNANCE retention only. The lock is read without a HEAD,
// which an SSE-C version refuses without its key.
func TestDeleteVersionNamesTheLock(t *testing.T) {
	tests := []struct {
		name       string
		giveServer http.HandlerFunc
		wantKind   string
		wantDetail string
	}{
		{"governance", lockedVersion("GOVERNANCE", "OFF", 0), rpc.KindLocked, LockedGovernance},
		{"compliance", lockedVersion("COMPLIANCE", "OFF", 0), rpc.KindLocked, LockedCompliance},
		{"legal hold", lockedVersion("", "ON", 0), rpc.KindLocked, LockedLegalHold},
		{"not locked", lockedVersion("", "OFF", 0), rpc.KindAccessDenied, "AccessDenied"},
		{"lock unreadable", lockedVersion("", "OFF", http.StatusForbidden), rpc.KindAccessDenied,
			DetailLockUnknown},
		{"delete marker", lockedVersion("", "OFF", http.StatusMethodNotAllowed), rpc.KindAccessDenied,
			"AccessDenied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeS3{script: []http.HandlerFunc{tt.giveServer}}
			c := newFakeClientOf(t, f, minio.ID)
			for name, del := range map[string]func() error{
				"DeleteVersion": func() error { return DeleteVersion(t.Context(), c, "b", "k", "v1") },
				"DeleteVersionBypass": func() error {
					return DeleteVersionBypass(t.Context(), c, "b", "k", "v1")
				},
			} {
				err := del()
				e := rpc.AsError(err)
				if e.Kind() != tt.wantKind || e.Data.Detail != tt.wantDetail {
					t.Errorf("%s() = %v (detail %q), want kind %s, detail %q",
						name, err, e.Data.Detail, tt.wantKind, tt.wantDetail)
				}
				if tt.wantDetail == DetailLockUnknown && e.Data.Params["reason"] == "" {
					t.Errorf("%s() params = %v, want the reason the lock is unknown", name, e.Data.Params)
				}
			}
		})
	}
}

func TestLockErrorEndsWithTheRetention(t *testing.T) {
	now := time.Now()
	until := now.Add(time.Hour)
	info := ObjectInfo{LockMode: "COMPLIANCE", RetainUntil: &until}
	if e := rpc.AsError(LockError(info, now)); e.Data.Detail != LockedCompliance {
		t.Errorf("LockError(compliance, before the date) detail = %q, want %q",
			e.Data.Detail, LockedCompliance)
	}
	if err := LockError(info, until.Add(time.Second)); err != nil {
		t.Errorf("LockError(compliance, after the date) = %v, want nil", err)
	}
	if err := LockError(ObjectInfo{}, now); err != nil {
		t.Errorf("LockError(no lock) = %v, want nil", err)
	}
}
