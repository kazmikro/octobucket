package s3x

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"octobucket/backend/internal/source"
)

// A bucket's profile does not offer a move CheckMoveSource would refuse:
// out of a bucket that has or had versioning. Versioning that cannot be read
// leaves the move unknown, and a provider that cannot move is not asked.
func TestMoveOfBucket(t *testing.T) {
	supported := []source.Feature{{ID: source.FeatureMove, Status: source.StatusSupported}}
	tests := []struct {
		name         string
		giveFeatures []source.Feature
		giveStatus   string // versioning status, or "error:<HTTP status> <code>"
		want         *source.Feature
		wantRequests int32
	}{
		{name: "never versioned", giveFeatures: supported, giveStatus: "", wantRequests: 1},
		{name: "versioned", giveFeatures: supported, giveStatus: "Enabled", wantRequests: 1,
			want: &source.Feature{ID: source.FeatureMove, Status: source.StatusUnsupported,
				Reason: source.ReasonMoveVersioned, Source: source.OriginProbe}},
		{name: "suspended", giveFeatures: supported, giveStatus: "Suspended", wantRequests: 1,
			want: &source.Feature{ID: source.FeatureMove, Status: source.StatusUnsupported,
				Reason: source.ReasonMoveVersioned, Source: source.OriginProbe}},
		{name: "versioning denied", giveFeatures: supported, giveStatus: "error:403 AccessDenied",
			wantRequests: 1,
			want: &source.Feature{ID: source.FeatureMove, Status: source.StatusUnknown,
				Source: source.OriginProbe}},
		{name: "no versioning API", giveFeatures: supported, giveStatus: "error:501 NotImplemented",
			wantRequests: 1},
		{name: "provider cannot move",
			giveFeatures: []source.Feature{{ID: source.FeatureMove, Status: source.StatusUnsupported,
				Reason: source.ReasonMoveNeedsConditionalDelete}},
			giveStatus: "Enabled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var status int
				var code string
				if _, err := fmt.Sscanf(tt.giveStatus, "error:%d %s", &status, &code); err == nil {
					s3Error(w, status, code)
					return
				}
				fmt.Fprintf(w, `<VersioningConfiguration><Status>%s</Status></VersioningConfiguration>`,
					tt.giveStatus)
			})
			got, ok := moveOfBucket(t.Context(), newServerClient(t, h), "b", tt.giveFeatures)
			switch {
			case tt.want == nil && ok:
				t.Errorf("moveOfBucket() = %+v, want no change", got)
			case tt.want != nil && (!ok || got.ID != tt.want.ID || got.Status != tt.want.Status ||
				got.Reason != tt.want.Reason || got.Source != tt.want.Source):
				t.Errorf("moveOfBucket() = %+v, %v; want %+v", got, ok, *tt.want)
			}
			if n := requests.Load(); n != tt.wantRequests {
				t.Errorf("moveOfBucket() made %d requests, want %d", n, tt.wantRequests)
			}
		})
	}
}
