package s3kind_test

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// keyless is a provider without customer keys.
type keyless struct{ namespaced }

func (keyless) Matrix() []source.Feature {
	return []source.Feature{{ID: source.FeatureSSEC, Status: source.StatusUnsupported}}
}

type keyed struct{ namespaced }

func (keyed) Matrix() []source.Feature {
	return []source.Feature{{ID: source.FeatureSSEC, Status: source.StatusPartial}}
}

func TestWarnings(t *testing.T) {
	tests := []struct {
		name         string
		giveProvider source.Provider
		giveSettings string
		want         []source.Warning
	}{
		{"https", keyed{}, `{"endpoint":"https://s3.example.com"}`, nil},
		{"sdk endpoint", keyed{}, `{"region":"eu-central-1"}`, nil},
		{"plain http, public", keyed{}, `{"endpoint":"http://s3.example.com"}`,
			[]source.Warning{{Code: s3kind.WarningPlainHTTP, Field: "endpoint", NeedsAck: true}}},
		{"plain http, a host name", keyed{}, `{"endpoint":"http://localhost:9000"}`,
			[]source.Warning{{Code: s3kind.WarningPlainHTTP, Field: "endpoint", NeedsAck: true}}},
		{"plain http, loopback", keyed{}, `{"endpoint":"http://127.0.0.1:9000"}`,
			[]source.Warning{{Code: s3kind.WarningPlainHTTP, Field: "endpoint"}}},
		{"unverified TLS, customer keys", keyed{}, `{"endpoint":"https://s3.example.com","insecureTls":true}`,
			[]source.Warning{{Code: s3kind.WarningInsecureTLS, Field: "insecureTls"},
				{Code: s3kind.WarningInsecureTLSKeys, Field: "insecureTls"}}},
		{"unverified TLS, no customer keys", keyless{}, `{"endpoint":"https://s3.example.com","insecureTls":true}`,
			[]source.Warning{{Code: s3kind.WarningInsecureTLS, Field: "insecureTls"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := s3kind.Kind{}.Warnings(tt.giveProvider, json.RawMessage(tt.giveSettings))
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Warnings() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestKnownLocal(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1": true, "127.5.6.7": true, "::1": true, "10.0.0.1": true, "172.31.255.1": true,
		"192.168.0.1": true, "fd12::1": true, "169.254.0.9": true, "fe80::1": true,
		"::ffff:192.168.0.1": true,
		"localhost":          false, "nas.local": false, "8.8.8.8": false, "172.32.0.1": false,
		"2001:db8::1": false, "": false,
	} {
		if got := s3kind.KnownLocal(host); got != want {
			t.Errorf("KnownLocal(%q) = %v, want %v", host, got, want)
		}
	}
}
