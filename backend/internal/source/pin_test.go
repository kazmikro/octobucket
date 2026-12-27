package source

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestCheckPin(t *testing.T) {
	presented := Pin{Value: "v2", Fingerprint: "SHA256:new"}
	tests := []struct {
		name       string
		givePinned *Pin
		wantDetail string
		wantParams map[string]any
	}{
		{name: "pinned", givePinned: &Pin{Value: "v2", Fingerprint: "SHA256:new"}},
		{name: "no pin", wantDetail: ProblemIdentityUnknown, wantParams: map[string]any{"pin": presented}},
		{name: "empty pin", givePinned: &Pin{}, wantDetail: ProblemIdentityUnknown,
			wantParams: map[string]any{"pin": presented}},
		{name: "another", givePinned: &Pin{Value: "v1", Fingerprint: "SHA256:old"},
			wantDetail: ProblemIdentityChanged,
			wantParams: map[string]any{"pinned": "SHA256:old", "presented": "SHA256:new"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckPin("hostKey", tt.givePinned, presented)
			if tt.wantDetail == "" {
				if err != nil {
					t.Fatalf("CheckPin() = %v, want nil", err)
				}
				return
			}
			var re *rpc.Error
			if !errors.As(err, &re) || re.Kind() != rpc.KindUntrusted || re.Data.Field != "hostKey" ||
				re.Data.Detail != tt.wantDetail {
				t.Fatalf("CheckPin() = %v, want untrusted %s on hostKey", err, tt.wantDetail)
			}
			if diff := cmp.Diff(tt.wantParams, re.Data.Params); diff != "" {
				t.Errorf("CheckPin() params mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
