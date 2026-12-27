package rustfs

import (
	"errors"
	"testing"

	"github.com/aws/smithy-go"

	"octobucket/backend/internal/rpc"
)

func TestClassifyError(t *testing.T) {
	tests := []struct {
		name     string
		give     error
		wantKind string
	}{
		{
			"tampered session token",
			&smithy.GenericAPIError{Code: "InvalidRequest", Message: "invalid token3"},
			rpc.KindAuth,
		},
		{"other invalid request", &smithy.GenericAPIError{Code: "InvalidRequest", Message: "bad part"}, ""},
		{"not an API error", errors.New("boom"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := quirks{}.ClassifyError(tt.give)
			var kind string
			if got != nil {
				kind = got.Kind()
			}
			if kind != tt.wantKind {
				t.Errorf("ClassifyError(%v) kind = %q, want %q", tt.give, kind, tt.wantKind)
			}
		})
	}
}
