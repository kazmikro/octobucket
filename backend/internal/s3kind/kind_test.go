package s3kind_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

func ptr(s string) *string { return &s }

// normalize runs the S3 kind on a draft of provider with settings.
func normalize(
	t *testing.T, provider string, settings map[string]any, secrets map[string]*string,
	mode source.SecretMode,
) (s3kind.Settings, error) {
	t.Helper()
	p, ok := builtin.DebugRegistry().Provider(provider)
	if !ok {
		t.Fatalf("DebugRegistry().Provider(%s) not found", provider)
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatalf("json.Marshal(%v): %v", settings, err)
	}
	d := source.Draft{Name: "n", Provider: provider, Settings: raw, Secrets: secrets}
	nerr := s3kind.Kind{}.Normalize(p, &d, mode)
	s, err := s3kind.DecodeSettings(d.Settings)
	if err != nil {
		t.Fatalf("DecodeSettings(%s): %v", d.Settings, err)
	}
	return s, nerr
}

// codes returns "field/code" of every problem of err.
func codes(err error) []string {
	var out []string
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, x := range j.Unwrap() {
				walk(x)
			}
			return
		}
		var re *rpc.Error
		if errors.As(e, &re) {
			out = append(out, re.Data.Field+"/"+re.Data.Detail)
		} else if e != nil {
			out = append(out, "not a problem: "+e.Error())
		}
	}
	walk(err)
	return out
}

func TestNormalizeDerivesTheEndpoint(t *testing.T) {
	secret := map[string]*string{s3kind.SecretAccessKey: ptr("s")}
	tests := []struct {
		giveProvider string
		giveSettings map[string]any
		wantEndpoint string
		wantRegion   string
	}{
		{
			giveProvider: "hetzner",
			giveSettings: map[string]any{"region": "nbg1", "accessKeyId": "AK"},
			wantEndpoint: "https://nbg1.your-objectstorage.com",
			wantRegion:   "nbg1",
		},
		{
			giveProvider: "hetzner",
			giveSettings: map[string]any{"accessKeyId": "AK"},
			wantEndpoint: "https://fsn1.your-objectstorage.com",
			wantRegion:   "fsn1",
		},
		{
			giveProvider: "r2",
			giveSettings: map[string]any{"params": map[string]any{"accountId": "0123456789abcdef0123456789abcdef"}, "accessKeyId": "AK"},
			wantEndpoint: "https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com",
			wantRegion:   "auto",
		},
		{
			giveProvider: "r2",
			giveSettings: map[string]any{
				"params": map[string]any{"accountId": "0123456789abcdef0123456789abcdef", "jurisdiction": "eu"}, "accessKeyId": "AK",
			},
			wantEndpoint: "https://0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com",
			wantRegion:   "auto",
		},
		{
			giveProvider: "r2",
			giveSettings: map[string]any{
				"params":      map[string]any{"accountId": "0123456789abcdef0123456789abcdef", "jurisdiction": "fedramp"},
				"accessKeyId": "AK",
			},
			wantEndpoint: "https://0123456789abcdef0123456789abcdef.fedramp.r2.cloudflarestorage.com",
			wantRegion:   "auto",
		},
		{
			giveProvider: "b2",
			giveSettings: map[string]any{"region": "eu-central-003", "accessKeyId": "AK"},
			wantEndpoint: "https://s3.eu-central-003.backblazeb2.com",
			wantRegion:   "eu-central-003",
		},
		{
			giveProvider: "aws",
			giveSettings: map[string]any{"accessKeyId": "AK"},
			wantRegion:   "eu-central-1",
		},
		{
			giveProvider: "hetzner",
			giveSettings: map[string]any{"endpoint": " https://own.example.com/ ", "accessKeyId": "AK"},
			wantEndpoint: "https://own.example.com",
			wantRegion:   "fsn1",
		},
	}
	for _, tt := range tests {
		s, err := normalize(t, tt.giveProvider, tt.giveSettings, secret, source.SecretRequired)
		if err != nil {
			t.Errorf("Normalize(%s, %v): %v", tt.giveProvider, tt.giveSettings, err)
			continue
		}
		if s.Endpoint != tt.wantEndpoint {
			t.Errorf("Normalize(%s, %v) endpoint = %q, want %q",
				tt.giveProvider, tt.giveSettings, s.Endpoint, tt.wantEndpoint)
		}
		if s.Region != tt.wantRegion {
			t.Errorf("Normalize(%s, %v) region = %q, want %q",
				tt.giveProvider, tt.giveSettings, s.Region, tt.wantRegion)
		}
	}
}

func TestNormalizeParams(t *testing.T) {
	secret := map[string]*string{s3kind.SecretAccessKey: ptr("s")}
	s, _ := normalize(t, "r2", map[string]any{"params": map[string]any{"accountId": " a "},
		"accessKeyId": "AK"}, secret, source.SecretRequired)
	want := map[string]string{"accountId": "a", "jurisdiction": "default"}
	if diff := cmp.Diff(want, s.Params); diff != "" {
		t.Errorf("Normalize(r2, no jurisdiction) params mismatch (-want +got):\n%s", diff)
	}
	s, _ = normalize(t, "hetzner", map[string]any{"accessKeyId": "AK"}, secret, source.SecretRequired)
	if s.Params != nil {
		t.Errorf("Normalize(hetzner) params = %v, want none", s.Params)
	}
	p, _ := builtin.Registry().Provider("hetzner")
	d := source.Draft{Provider: "hetzner",
		Settings: json.RawMessage(`{"params":{"jurisdiction":"eu"},"accessKeyId":"AK"}`)}
	err := s3kind.Kind{}.Normalize(p, &d, source.SecretOptional)
	if k := rpc.AsError(err).Kind(); k != rpc.KindInvalidParams {
		t.Errorf("Normalize(hetzner, %s) = %v, want kind %s: hetzner has no params",
			d.Settings, err, rpc.KindInvalidParams)
	}
}

func TestNormalizePathStyleDefaultsToThePreset(t *testing.T) {
	secret := map[string]*string{s3kind.SecretAccessKey: ptr("s")}
	s, _ := normalize(t, "hetzner", map[string]any{"accessKeyId": "AK"}, secret, source.SecretRequired)
	if !s.PathStyle {
		t.Error("Normalize(hetzner) pathStyle = false, want the preset's true")
	}
	s, _ = normalize(t, "hetzner", map[string]any{"accessKeyId": "AK", "pathStyle": false}, secret,
		source.SecretRequired)
	if s.PathStyle {
		t.Error("Normalize(hetzner, pathStyle false) pathStyle = true, want the explicit false")
	}
}

func TestNormalizeCodes(t *testing.T) {
	secret := map[string]*string{s3kind.SecretAccessKey: ptr("s")}
	tests := []struct {
		name         string
		giveProvider string
		giveSettings map[string]any
		giveSecrets  map[string]*string
		giveMode     source.SecretMode
		want         []string
	}{
		{
			name:         "valid",
			giveProvider: "minio",
			giveSettings: map[string]any{"endpoint": "http://h:9000", "accessKeyId": "AK"},
			giveSecrets:  secret,
			giveMode:     source.SecretRequired,
		},
		{
			name:         "minio needs an endpoint",
			giveProvider: "minio",
			giveSettings: map[string]any{"accessKeyId": "AK"},
			giveSecrets:  secret,
			giveMode:     source.SecretRequired,
			want:         []string{"endpoint/" + s3kind.ProblemEndpointRequired},
		},
		{
			name:         "scheme",
			giveProvider: "minio",
			giveSettings: map[string]any{"endpoint": "ftp://x", "accessKeyId": "AK"},
			giveSecrets:  secret,
			giveMode:     source.SecretRequired,
			want:         []string{"endpoint/" + s3kind.ProblemEndpointNotHTTP},
		},
		{
			name:         "no host",
			giveProvider: "minio",
			giveSettings: map[string]any{"endpoint": "http://", "accessKeyId": "AK"},
			giveSecrets:  secret,
			giveMode:     source.SecretRequired,
			want:         []string{"endpoint/" + s3kind.ProblemEndpointNotHTTP},
		},
		{
			name:         "r2 needs an account",
			giveProvider: "r2",
			giveSettings: map[string]any{"accessKeyId": "AK"},
			giveSecrets:  secret,
			giveMode:     source.SecretRequired,
			want:         []string{"params.accountId/" + source.ProblemFieldRequired},
		},
		{
			name:         "r2 with an endpoint of its own needs no account",
			giveProvider: "r2",
			giveSettings: map[string]any{"endpoint": "https://own.example.com", "accessKeyId": "AK"},
			giveSecrets:  secret,
			giveMode:     source.SecretRequired,
		},
		{
			name:         "unknown jurisdiction",
			giveProvider: "r2",
			giveSettings: map[string]any{
				"params": map[string]any{"accountId": "0123456789abcdef0123456789abcdef", "jurisdiction": "mars"}, "accessKeyId": "AK",
			},
			giveSecrets: secret,
			giveMode:    source.SecretRequired,
			want:        []string{"params.jurisdiction/" + source.ProblemChoiceUnknown},
		},
		{
			name:         "all at once",
			giveProvider: "minio",
			giveSettings: map[string]any{"caCert": "not a cert"},
			giveMode:     source.SecretRequired,
			want: []string{
				"endpoint/" + s3kind.ProblemEndpointRequired,
				"accessKeyId/" + s3kind.ProblemAccessKeyRequired,
				"secretAccessKey/" + s3kind.ProblemSecretRequired,
				"caCert/" + source.ProblemCACertInvalid,
			},
		},
		{
			name:         "empty secret on create",
			giveProvider: "aws",
			giveSettings: map[string]any{"accessKeyId": "AK"},
			giveSecrets:  map[string]*string{s3kind.SecretAccessKey: ptr("")},
			giveMode:     source.SecretRequired,
			want:         []string{"secretAccessKey/" + s3kind.ProblemSecretRequired},
		},
		{
			name:         "no secret on update",
			giveProvider: "aws",
			giveSettings: map[string]any{"accessKeyId": "AK"},
			giveMode:     source.SecretOptional,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalize(t, tt.giveProvider, tt.giveSettings, tt.giveSecrets, tt.giveMode)
			if diff := cmp.Diff(tt.want, codes(err)); diff != "" {
				t.Errorf("Normalize(%s, %v) problems mismatch (-want +got):\n%s",
					tt.giveProvider, tt.giveSettings, diff)
			}
		})
	}
}

func TestNormalizeRefusesUnknownSettings(t *testing.T) {
	p, _ := builtin.Registry().Provider("minio")
	d := source.Draft{Provider: "minio", Settings: json.RawMessage(`{"bogus": 1}`)}
	err := s3kind.Kind{}.Normalize(p, &d, source.SecretOptional)
	if k := rpc.AsError(err).Kind(); k != rpc.KindInvalidParams {
		t.Errorf("Normalize(%s) = %v, want kind %s", d.Settings, err, rpc.KindInvalidParams)
	}
}

func TestSummary(t *testing.T) {
	reg := builtin.Registry()
	tests := []struct {
		giveProvider, giveSettings, want string
	}{
		{"minio", `{"endpoint":"http://127.0.0.1:19000","region":"us-east-1"}`, "127.0.0.1:19000"},
		{"hetzner", `{"endpoint":"https://fsn1.your-objectstorage.com","region":"fsn1"}`,
			"fsn1.your-objectstorage.com"},
		{"aws", `{"region":"eu-central-1"}`, "eu-central-1"},
	}
	for _, tt := range tests {
		p, _ := reg.Provider(tt.giveProvider)
		if got := (s3kind.Kind{}).Summary(p, json.RawMessage(tt.giveSettings)); got != tt.want {
			t.Errorf("Summary(%s, %s) = %q, want %q", tt.giveProvider, tt.giveSettings, got, tt.want)
		}
	}
}

func TestStorageKey(t *testing.T) {
	reg := builtin.Registry()
	key := func(provider, settings string) string {
		p, _ := reg.Provider(provider)
		return s3kind.Kind{}.StorageKey(p, json.RawMessage(settings))
	}
	tests := []struct {
		name     string
		giveA    [2]string
		giveB    [2]string
		wantSame bool
	}{
		{
			name:     "provider and case do not matter",
			giveA:    [2]string{"minio", `{"endpoint":"http://127.0.0.1:19000"}`},
			giveB:    [2]string{"custom", `{"endpoint":"HTTP://127.0.0.1:19000/"}`},
			wantSame: true,
		},
		{
			name:     "default port",
			giveA:    [2]string{"minio", `{"endpoint":"https://s3.example.com"}`},
			giveB:    [2]string{"minio", `{"endpoint":"https://s3.example.com:443"}`},
			wantSame: true,
		},
		{
			name:  "other port",
			giveA: [2]string{"minio", `{"endpoint":"http://127.0.0.1:19000"}`},
			giveB: [2]string{"minio", `{"endpoint":"http://127.0.0.1:19001"}`},
		},
		{
			name:  "aws is global",
			giveA: [2]string{"aws", `{"region":"eu-central-1"}`},
			giveB: [2]string{"aws",
				`{"region":"us-east-1","endpoint":"https://s3.us-east-1.amazonaws.com"}`},
			wantSame: true,
		},
		{
			name:  "r2 accounts differ",
			giveA: [2]string{"r2", `{"endpoint":"https://acc1.r2.cloudflarestorage.com"}`},
			giveB: [2]string{"r2", `{"endpoint":"https://acc2.r2.cloudflarestorage.com"}`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, b := key(tt.giveA[0], tt.giveA[1]), key(tt.giveB[0], tt.giveB[1])
			if got := a == b; got != tt.wantSame {
				t.Errorf("StorageKey(%v) = %q, StorageKey(%v) = %q: same = %v, want %v",
					tt.giveA, a, tt.giveB, b, got, tt.wantSame)
			}
		})
	}
}

func TestStorageRoot(t *testing.T) {
	p, _ := builtin.Registry().Provider("minio")
	raw := json.RawMessage(`{"endpoint":"http://127.0.0.1:19000"}`)
	if got := (s3kind.Kind{}).StorageRoot(p, raw); got != "" {
		t.Errorf("StorageRoot(%s) = %q, want the top of the storage", raw, got)
	}
}

// A key prefix stays byte for byte; what rclone would clean or encode is
// refused rather than changed.
func TestNormalizePrefix(t *testing.T) {
	long := strings.Repeat("a", 1023)
	tests := []struct {
		name    string
		give    string
		want    string
		wantErr error
	}{
		{name: "root", give: "", want: ""},
		{name: "folder", give: "reports/2026/", want: "reports/2026"},
		{name: "without slash", give: "reports", want: "reports"},
		{name: "backslash", give: `reports\2026/`, want: `reports\2026`},
		{name: "spaces, dots, percent", give: " a. /b..c/%2F/", want: " a. /b..c/%2F"},
		{name: "unicode", give: "日本/a．b/a／b/", want: "日本/a．b/a／b"},
		{name: "longest", give: long + "/", want: long},
		{name: "too long", give: long + "a/", wantErr: source.ErrPrefixUnsupported},
		{name: "only slash", give: "/", wantErr: source.ErrPrefixUnsupported},
		{name: "leading slash", give: "/a/", wantErr: source.ErrPrefixUnsupported},
		{name: "two trailing slashes", give: "a//", wantErr: source.ErrPrefixUnsupported},
		{name: "empty element", give: "a//b/", wantErr: source.ErrPrefixUnsupported},
		{name: "dot", give: "a/./b/", wantErr: source.ErrPrefixUnsupported},
		{name: "dot-dot", give: "../a/", wantErr: source.ErrPrefixUnsupported},
		{name: "control", give: "a\x01b/", wantErr: source.ErrPrefixUnsupported},
		{name: "control picture", give: "a\u2401b/", wantErr: source.ErrPrefixUnsupported},
		{name: "rclone quote", give: "a\u201bb/", wantErr: source.ErrPrefixUnsupported},
		{name: "invalid utf-8", give: "a\xffb/", wantErr: source.ErrPrefixUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := (s3kind.Kind{}).NormalizePrefix(tt.give)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Errorf("NormalizePrefix(%q) = %q, %v, want %q, %v",
					tt.give, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestPresetMode(t *testing.T) {
	tests := []struct {
		giveProvider string
		wantMode     s3kind.EndpointMode
		wantParams   int
	}{
		{"hetzner", s3kind.EndpointDerived, 0},
		{"r2", s3kind.EndpointDerived, 2},
		{"minio", s3kind.EndpointRequired, 0},
		{"aws", s3kind.EndpointSDKDefault, 0},
	}
	for _, tt := range tests {
		p, _ := s3kind.Lookup(builtin.DebugRegistry(), tt.giveProvider)
		pr := p.Preset()
		if got := pr.Mode(); got != tt.wantMode {
			t.Errorf("Preset(%s).Mode() = %v, want %v", tt.giveProvider, got, tt.wantMode)
		}
		if len(pr.Params) != tt.wantParams {
			t.Errorf("Preset(%s).Params = %v, want %d", tt.giveProvider, pr.Params, tt.wantParams)
		}
	}
}
