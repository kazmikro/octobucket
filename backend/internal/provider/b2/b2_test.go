package b2

import (
	"testing"
	"time"

	"github.com/aws/smithy-go"

	"octobucket/backend/internal/s3kind"
)

func TestClassifyError(t *testing.T) {
	tests := []struct {
		name       string
		give       error
		wantDetail string
	}{
		{"master key", &smithy.GenericAPIError{Code: "InvalidAccessKeyId",
			Message: "Malformed Access Key Id"}, DetailKeyNotForS3},
		{"unknown application key", &smithy.GenericAPIError{Code: "InvalidAccessKeyId",
			Message: "The key '0031234' is not valid"}, ""},
		{"other code", &smithy.GenericAPIError{Code: "AccessDenied",
			Message: "Malformed Access Key Id"}, ""},
		{"cap exceeded", &smithy.GenericAPIError{Code: "AccessDenied",
			Message: "Cannot download file, download bandwidth or transaction (Class B) cap " +
				"exceeded. See the Caps & Alerts page to increase your cap."}, DetailCapExceeded},
		{"denied", &smithy.GenericAPIError{Code: "AccessDenied", Message: "not entitled"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := (quirks{}).ClassifyError(tt.give)
			if tt.wantDetail == "" {
				if got != nil {
					t.Errorf("ClassifyError(%v) = %v, want nil", tt.give, got)
				}
				return
			}
			if got == nil || got.Data.Detail != tt.wantDetail {
				t.Errorf("ClassifyError(%v) = %+v, want detail %q", tt.give, got, tt.wantDetail)
			}
		})
	}
}

func TestValidateBucketName(t *testing.T) {
	tests := []struct {
		giveName string
		want     string
	}{
		{"photos", ""},
		{"my.photos-2026", ""},
		{"short", s3kind.BucketNameLength},
		{"b2-photos", s3kind.BucketNameReserved},
		{"Photos", s3kind.BucketNameChars},
	}
	for _, tt := range tests {
		t.Run(tt.giveName, func(t *testing.T) {
			if got := (quirks{}).ValidateBucketName(tt.giveName).Code; got != tt.want {
				t.Errorf("ValidateBucketName(%q) = %q, want %q", tt.giveName, got, tt.want)
			}
		})
	}
}

func TestBusyBackoff(t *testing.T) {
	tests := []struct {
		giveAttempt int
		wantMin     time.Duration
		wantMax     time.Duration
	}{
		{1, 500 * time.Millisecond, time.Second},
		{3, 2 * time.Second, 4 * time.Second},
		{6, 15 * time.Second, 30 * time.Second},
		{9, 15 * time.Second, 30 * time.Second},
	}
	for _, tt := range tests {
		for range 50 {
			got, err := (busyBackoff{}).BackoffDelay(tt.giveAttempt, nil)
			if err != nil || got < tt.wantMin || got > tt.wantMax {
				t.Fatalf("BackoffDelay(%d) = %v, %v; want %v..%v",
					tt.giveAttempt, got, err, tt.wantMin, tt.wantMax)
			}
		}
	}
}
