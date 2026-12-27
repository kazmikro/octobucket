package app

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// provider.resolve and connection.profile carry the warnings of the
// settings; saving one that needs it asks for the acknowledgement.
func TestWarningsOfSettings(t *testing.T) {
	a := newConnApp(t)
	secret := "s"
	draft := conn.Input{Name: "n", Provider: minio.ID,
		Settings: json.RawMessage(`{"endpoint":"http://s3.example.com:9000","accessKeyId":"AK","insecureTls":true}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}}
	res, err := a.resolveProvider(t.Context(), resolveParams{Draft: draft})
	if err != nil {
		t.Fatalf("resolveProvider(): %v", err)
	}
	want := []source.Warning{
		{Code: s3kind.WarningPlainHTTP, Field: "endpoint", NeedsAck: true},
		{Code: s3kind.WarningInsecureTLS, Field: "insecureTls"},
		{Code: s3kind.WarningInsecureTLSKeys, Field: "insecureTls"},
	}
	if diff := cmp.Diff(want, res.Warnings); diff != "" {
		t.Errorf("resolveProvider() warnings mismatch (-want +got):\n%s", diff)
	}
	if len(res.FieldErrors) != 0 {
		t.Errorf("resolveProvider() field errors = %v, want none: a warning is no problem", res.FieldErrors)
	}

	if _, err := a.createConnection(t.Context(), draft); err == nil {
		t.Fatal("createConnection(plain http, no acknowledgement) succeeded, want refused")
	}
	draft.Acknowledged = []string{s3kind.WarningPlainHTTP}
	c, err := a.createConnection(t.Context(), draft)
	if err != nil {
		t.Fatalf("createConnection(acknowledged): %v", err)
	}
	p, err := a.connectionProfile(t.Context(), profileParams{ConnID: c.ID})
	if err != nil {
		t.Fatalf("connectionProfile(): %v", err)
	}
	if diff := cmp.Diff(want, p.Warnings); diff != "" {
		t.Errorf("connectionProfile() warnings mismatch (-want +got):\n%s", diff)
	}
}
