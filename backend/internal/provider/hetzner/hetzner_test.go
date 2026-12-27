package hetzner

import (
	"maps"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go"

	"octobucket/backend/internal/s3kind"
)

func TestRetryPhantomNoSuchBucket(t *testing.T) {
	tests := []struct {
		name string
		give error
		want aws.Ternary
	}{
		{"no message", &smithy.GenericAPIError{Code: "NoSuchBucket"}, aws.TrueTernary},
		{"SDK placeholder", &smithy.GenericAPIError{Code: "NoSuchBucket", Message: "UnknownError"},
			aws.TrueTernary},
		{"real answer", &smithy.GenericAPIError{Code: "NoSuchBucket",
			Message: "The specified bucket does not exist."}, aws.UnknownTernary},
		{"other code", &smithy.GenericAPIError{Code: "NoSuchKey"}, aws.UnknownTernary},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := retryPhantomNoSuchBucket(tt.give); got != tt.want {
				t.Errorf("retryPhantomNoSuchBucket(%v) = %v, want %v", tt.give, got, tt.want)
			}
		})
	}
}

func TestKeyPrincipal(t *testing.T) {
	tests := []struct {
		name        string
		giveValues  map[string]string
		want        string
		wantProblem s3kind.KeyGrantProblem
	}{
		{
			name:       "key of a project",
			giveValues: map[string]string{"project": " 12345678 ", "accessKey": "EXAMPLEKEY0123456789"},
			want:       "arn:aws:iam:::user/p12345678:EXAMPLEKEY0123456789",
		},
		{
			name:        "no project",
			giveValues:  map[string]string{"accessKey": "EXAMPLEKEY0123456789"},
			wantProblem: s3kind.KeyGrantProblem{Field: "project", Code: s3kind.KeyGrantFieldRequired},
		},
		{
			name:        "project with the p of the principal",
			giveValues:  map[string]string{"project": "p12345678", "accessKey": "EXAMPLEKEY0123456789"},
			wantProblem: s3kind.KeyGrantProblem{Field: "project", Code: s3kind.KeyGrantFieldFormat},
		},
		{
			name:        "no key",
			giveValues:  map[string]string{"project": "12345678"},
			wantProblem: s3kind.KeyGrantProblem{Field: "accessKey", Code: s3kind.KeyGrantFieldRequired},
		},
		{
			name:        "secret key instead of the access key",
			giveValues:  map[string]string{"project": "12345678", "accessKey": "not/an/access/key/00000"},
			wantProblem: s3kind.KeyGrantProblem{Field: "accessKey", Code: s3kind.KeyGrantFieldFormat},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, problem := keyPrincipals{}.Principal(tt.giveValues)
			if got != tt.want || problem != tt.wantProblem {
				t.Errorf("Principal() = %q, %+v, want %q, %+v", got, problem, tt.want, tt.wantProblem)
			}
		})
	}
}

func TestParseKeyPrincipal(t *testing.T) {
	want := map[string]string{"project": "12345678", "accessKey": "EXAMPLEKEY0123456789"}
	got, ok := keyPrincipals{}.Parse("arn:aws:iam:::user/p12345678:EXAMPLEKEY0123456789")
	if !ok || !maps.Equal(got, want) {
		t.Errorf("Parse() = %v, %v, want %v, true", got, ok, want)
	}
	for _, p := range []string{
		"*",
		"arn:aws:iam::123456789012:user/alice",
		"arn:aws:iam:::user/p12345678",
		"arn:aws:iam:::user/pabc:EXAMPLEKEY0123456789",
	} {
		if got, ok := (keyPrincipals{}).Parse(p); ok {
			t.Errorf("Parse(%q) = %v, true, want false", p, got)
		}
	}
}
