package s3x

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

type conditionalDeleteQuirks struct {
	s3kind.Default
}

func (conditionalDeleteQuirks) ConditionalDelete() bool { return true }

// A move is refused before anything is copied where DeleteCopied would refuse
// every source: without a conditional delete (no request is made), and from
// a bucket that has or had versioning.
func TestCheckMoveSource(t *testing.T) {
	tests := []struct {
		name         string
		giveQuirks   s3kind.Quirks
		giveStatus   string
		giveFail     string
		wantDetail   string
		wantKind     string
		wantRequests int32
	}{
		{name: "no conditional delete", giveQuirks: s3kind.Default{},
			wantDetail: source.ProblemMoveUnsupported, wantKind: rpc.KindValidation},
		{name: "never versioned", giveQuirks: conditionalDeleteQuirks{}, wantRequests: 1},
		{name: "versioned", giveQuirks: conditionalDeleteQuirks{}, giveStatus: "Enabled",
			wantDetail: source.ProblemMoveVersioned, wantKind: rpc.KindValidation, wantRequests: 1},
		{name: "suspended", giveQuirks: conditionalDeleteQuirks{}, giveStatus: "Suspended",
			wantDetail: source.ProblemMoveVersioned, wantKind: rpc.KindValidation, wantRequests: 1},
		{name: "versioning not readable", giveQuirks: conditionalDeleteQuirks{}, giveFail: "AccessDenied",
			wantDetail: "AccessDenied", wantKind: rpc.KindAccessDenied, wantRequests: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				switch {
				case !r.URL.Query().Has("versioning"):
					s3Error(w, http.StatusNotImplemented, "NotImplemented")
				case tt.giveFail != "":
					s3Error(w, http.StatusForbidden, tt.giveFail)
				case tt.giveStatus != "":
					fmt.Fprintf(w, `<VersioningConfiguration><Status>%s</Status></VersioningConfiguration>`, tt.giveStatus)
				default:
					fmt.Fprint(w, `<VersioningConfiguration/>`)
				}
			})
			o := &objects{c: newServerClient(t, srv), quirks: tt.giveQuirks, connID: "c", bucket: "b"}
			err := o.CheckMoveSource(t.Context())
			if got := requests.Load(); got != tt.wantRequests {
				t.Errorf("CheckMoveSource() made %d requests, want %d", got, tt.wantRequests)
			}
			if tt.wantKind == "" {
				if err != nil {
					t.Errorf("CheckMoveSource() = %v, want nil", err)
				}
				return
			}
			e := rpc.AsError(err)
			if err == nil || e.Kind() != tt.wantKind || e.Data.Detail != tt.wantDetail {
				t.Errorf("CheckMoveSource() = %v (detail %q), want %s %q", err, e.Data.Detail, tt.wantKind, tt.wantDetail)
			}
		})
	}
}
