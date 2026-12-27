package s3kind_test

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// Settings saved before providers declared their params keep working: the
// upgrade moves the params under "params", and the connection reaches the
// same storage, is listed the same and derives the same endpoint again.
func TestUpgradeSettings(t *testing.T) {
	tests := []struct {
		name         string
		giveProvider string
		giveSaved    string
		want         string
		wantChanged  bool
	}{
		{
			name:         "r2 with a jurisdiction",
			giveProvider: "r2",
			giveSaved: `{"endpoint":"https://0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com","region":"auto",` +
				`"accessKeyId":"AK","accountId":"0123456789abcdef0123456789abcdef","jurisdiction":"eu","pathStyle":true}`,
			want: `{"endpoint":"https://0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com","region":"auto",` +
				`"accessKeyId":"AK","params":{"accountId":"0123456789abcdef0123456789abcdef","jurisdiction":"eu"},"pathStyle":true}`,
			wantChanged: true,
		},
		{
			name:         "r2 with the default jurisdiction",
			giveProvider: "r2",
			giveSaved: `{"endpoint":"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com","region":"auto",` +
				`"accessKeyId":"AK","accountId":"0123456789abcdef0123456789abcdef","jurisdiction":"default","pathStyle":true,` +
				`"caCert":"PEM","insecureTls":true}`,
			want: `{"endpoint":"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com","region":"auto",` +
				`"accessKeyId":"AK","params":{"accountId":"0123456789abcdef0123456789abcdef","jurisdiction":"default"},` +
				`"pathStyle":true,"caCert":"PEM","insecureTls":true}`,
			wantChanged: true,
		},
		{
			name:         "r2 saved before jurisdictions",
			giveProvider: "r2",
			giveSaved: `{"endpoint":"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com","region":"auto",` +
				`"accessKeyId":"AK","accountId":"0123456789abcdef0123456789abcdef","pathStyle":true}`,
			want: `{"endpoint":"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com","region":"auto",` +
				`"accessKeyId":"AK","params":{"accountId":"0123456789abcdef0123456789abcdef"},"pathStyle":true}`,
			wantChanged: true,
		},
		{
			name:         "a provider without params",
			giveProvider: "hetzner",
			giveSaved: `{"endpoint":"https://fsn1.your-objectstorage.com","region":"fsn1",` +
				`"accessKeyId":"AK","pathStyle":true}`,
			want: `{"endpoint":"https://fsn1.your-objectstorage.com","region":"fsn1",` +
				`"accessKeyId":"AK","pathStyle":true}`,
		},
		{
			name:         "an account ID left from another provider",
			giveProvider: "hetzner",
			giveSaved: `{"endpoint":"https://fsn1.your-objectstorage.com","region":"fsn1",` +
				`"accessKeyId":"AK","accountId":"0123456789abcdef0123456789abcdef","pathStyle":true}`,
			want: `{"endpoint":"https://fsn1.your-objectstorage.com","region":"fsn1",` +
				`"accessKeyId":"AK","pathStyle":true}`,
			wantChanged: true,
		},
		{
			name:         "already upgraded",
			giveProvider: "r2",
			giveSaved: `{"endpoint":"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com","region":"auto",` +
				`"accessKeyId":"AK","params":{"accountId":"0123456789abcdef0123456789abcdef","jurisdiction":"default"},"pathStyle":true}`,
			want: `{"endpoint":"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com","region":"auto",` +
				`"accessKeyId":"AK","params":{"accountId":"0123456789abcdef0123456789abcdef","jurisdiction":"default"},"pathStyle":true}`,
		},
	}
	reg := builtin.Registry()
	k := s3kind.Kind{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := reg.Provider(tt.giveProvider)
			saved := json.RawMessage(tt.giveSaved)
			got, changed, err := k.UpgradeSettings(p, saved)
			if err != nil {
				t.Fatalf("UpgradeSettings(%s): %v", saved, err)
			}
			if changed != tt.wantChanged || string(got) != tt.want {
				t.Errorf("UpgradeSettings(%s) = %s, %v, want %s, %v",
					saved, got, changed, tt.want, tt.wantChanged)
			}
			if k.Summary(p, got) != k.Summary(p, saved) {
				t.Errorf("Summary() = %q after the upgrade, %q before",
					k.Summary(p, got), k.Summary(p, saved))
			}
			if k.StorageKey(p, got) != k.StorageKey(p, saved) {
				t.Errorf("StorageKey() = %q after the upgrade, %q before",
					k.StorageKey(p, got), k.StorageKey(p, saved))
			}
			old, _ := s3kind.DecodeSettings(saved)
			again := rederive(t, p, got)
			if again.Endpoint != old.Endpoint {
				t.Errorf("endpoint derived from %s = %q, saved %q", got, again.Endpoint, old.Endpoint)
			}
		})
	}
}

// rederive normalizes upgraded settings as a draft without the endpoint, so
// that the provider derives it from the params again (problems of other
// settings do not stop it).
func rederive(t *testing.T, p source.Provider, upgraded json.RawMessage) s3kind.Settings {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(upgraded, &m); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", upgraded, err)
	}
	m["endpoint"] = ""
	raw, _ := json.Marshal(m)
	d := source.Draft{Name: "n", Provider: p.ID(), Settings: raw}
	err := s3kind.Kind{}.Normalize(p, &d, source.SecretOptional)
	if err != nil && rpc.AsError(err).Kind() == rpc.KindInvalidParams {
		t.Fatalf("Normalize(%s): %v", raw, err)
	}
	s, err := s3kind.DecodeSettings(d.Settings)
	if err != nil {
		t.Fatalf("DecodeSettings(%s): %v", d.Settings, err)
	}
	return s
}

// Every field of the current settings is one the upgrade keeps.
func TestUpgradeSettingsKeepsEveryField(t *testing.T) {
	full := s3kind.Settings{
		Endpoint: "https://e", Region: "r", AccessKeyID: "AK", Params: map[string]string{"x": "y"},
		PathStyle: true, CACert: "PEM", InsecureTLS: true,
	}
	raw, _ := json.Marshal(full)
	p, _ := builtin.Registry().Provider("minio")
	got, changed, err := s3kind.Kind{}.UpgradeSettings(p, raw)
	if err != nil || changed {
		t.Fatalf("UpgradeSettings(%s) = %s, %v, %v; want it unchanged", raw, got, changed, err)
	}
	if diff := cmp.Diff(string(raw), string(got)); diff != "" {
		t.Errorf("UpgradeSettings() mismatch (-want +got):\n%s", diff)
	}
}
