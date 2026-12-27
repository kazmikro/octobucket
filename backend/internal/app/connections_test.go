package app

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/provider/ftpserver"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

func newConnApp(t *testing.T) *App {
	t.Helper()
	reg := builtin.DebugRegistry()
	m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
	if err != nil {
		t.Fatalf("conn.Open: %v", err)
	}
	if err := reg.Start(source.Env{Conns: m}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return &App{providers: reg, conns: m, storage: storage.NewOpener(m, reg)}
}

func TestResolveProvider(t *testing.T) {
	a := newConnApp(t)
	secret := "*"
	secrets := map[string]*string{s3kind.SecretAccessKey: &secret}
	draft := func(name, provider, settings string) conn.Input {
		return conn.Input{Name: name, Provider: provider, Settings: json.RawMessage(settings),
			Secrets: secrets}
	}
	tests := []struct {
		name         string
		give         resolveParams
		wantEndpoint string
		wantErrors   []fieldError
		wantDerived  []string
		wantTestable bool
	}{
		{
			name:         "derived endpoint",
			give:         resolveParams{Draft: draft("n", "hetzner", `{"region":"nbg1","accessKeyId":"AK"}`)},
			wantEndpoint: "https://nbg1.your-objectstorage.com",
			wantDerived:  []string{"endpoint"},
			wantTestable: true,
		},
		{
			name: "endpoint typed in",
			give: resolveParams{Draft: draft("n", "hetzner",
				`{"region":"nbg1","endpoint":"https://own.example.com","accessKeyId":"AK"}`)},
			wantEndpoint: "https://own.example.com",
			wantTestable: true,
		},
		{
			name: "saved endpoint that is the derived one",
			give: resolveParams{ID: "saved", Draft: draft("n", "hetzner",
				`{"region":"nbg1","endpoint":"https://nbg1.your-objectstorage.com/","accessKeyId":"AK"}`)},
			wantEndpoint: "https://nbg1.your-objectstorage.com",
			wantDerived:  []string{"endpoint"},
			wantTestable: true,
		},
		{
			name: "new connection: everything missing",
			give: resolveParams{Draft: conn.Input{Provider: "r2"}},
			wantErrors: []fieldError{
				{Field: "name", Reason: conn.ProblemNameRequired},
				{Field: "params.accountId", Reason: source.ProblemFieldRequired},
				{Field: "accessKeyId", Reason: s3kind.ProblemAccessKeyRequired},
				{Field: "secretAccessKey", Reason: s3kind.ProblemSecretRequired},
			},
			wantDerived: []string{"endpoint"},
		},
		{
			name: "only the name is missing",
			give: resolveParams{Draft: draft("", "minio",
				`{"endpoint":"http://h:9000","accessKeyId":"AK"}`)},
			wantEndpoint: "http://h:9000",
			wantErrors:   []fieldError{{Field: "name", Reason: conn.ProblemNameRequired}},
			wantTestable: true,
		},
		{
			name: "edited connection keeps its secret",
			give: resolveParams{ID: "saved", Draft: conn.Input{Name: "n", Provider: "r2",
				Settings: json.RawMessage(`{"params":{"accountId":"0123456789abcdef0123456789abcdef"},"accessKeyId":"AK"}`)}},
			wantEndpoint: "https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com",
			wantDerived:  []string{"endpoint"},
			wantTestable: true,
		},
		{
			name: "r2 in a jurisdiction",
			give: resolveParams{Draft: draft("n", "r2",
				`{"params":{"accountId":"0123456789abcdef0123456789abcdef","jurisdiction":"eu"},"accessKeyId":"AK"}`)},
			wantEndpoint: "https://0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com",
			wantDerived:  []string{"endpoint"},
			wantTestable: true,
		},
		{
			name: "unknown jurisdiction",
			give: resolveParams{Draft: draft("n", "r2",
				`{"params":{"accountId":"0123456789abcdef0123456789abcdef","jurisdiction":"mars"},"accessKeyId":"AK"}`)},
			wantErrors:  []fieldError{{Field: "params.jurisdiction", Reason: source.ProblemChoiceUnknown}},
			wantDerived: []string{"endpoint"},
		},
		{
			name:       "custom needs an endpoint",
			give:       resolveParams{Draft: draft("n", "custom", `{"accessKeyId":"AK"}`)},
			wantErrors: []fieldError{{Field: "endpoint", Reason: s3kind.ProblemEndpointRequired}},
		},
		{
			name:         "aws leaves the endpoint to the SDK",
			give:         resolveParams{Draft: draft("n", "aws", `{"accessKeyId":"AK"}`)},
			wantTestable: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := a.resolveProvider(t.Context(), tt.give)
			if err != nil {
				t.Fatalf("resolveProvider: %v", err)
			}
			raw, ok := res.Settings.(json.RawMessage)
			if !ok {
				t.Fatalf("resolveProvider().Settings is %T, want json.RawMessage", res.Settings)
			}
			s, err := s3kind.DecodeSettings(raw)
			if err != nil {
				t.Errorf("DecodeSettings(%s): %v", raw, err)
			} else if s.Endpoint != tt.wantEndpoint {
				t.Errorf("resolveProvider() endpoint = %q, want %q", s.Endpoint, tt.wantEndpoint)
			}
			if diff := cmp.Diff(tt.wantErrors, res.FieldErrors, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("resolveProvider() field errors mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantDerived, res.Derived, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("resolveProvider() derived mismatch (-want +got):\n%s", diff)
			}
			if res.Testable != tt.wantTestable {
				t.Errorf("resolveProvider() testable = %v, want %v", res.Testable, tt.wantTestable)
			}
		})
	}
	if *secrets[s3kind.SecretAccessKey] != "*" || len(secrets) != 1 {
		t.Errorf("resolveProvider() changed the secrets of the draft: %v", secrets)
	}
}

// A problem with values in its text carries them in the field error.
func TestResolveProviderSendsParams(t *testing.T) {
	a := newConnApp(t)
	res, err := a.resolveProvider(t.Context(), resolveParams{Draft: conn.Input{
		Name: "n", Provider: ftpserver.New().ID(), Settings: json.RawMessage(`{"host":"h","port":70000}`),
	}})
	if err != nil {
		t.Fatalf("resolveProvider: %v", err)
	}
	want := []fieldError{{Field: "port", Reason: "portInvalid", Params: map[string]any{"min": 1, "max": 65535}}}
	if diff := cmp.Diff(want, res.FieldErrors); diff != "" {
		t.Errorf("resolveProvider() field errors mismatch (-want +got):\n%s", diff)
	}
}

func TestResolveProviderErrors(t *testing.T) {
	a := newConnApp(t)
	res, err := a.resolveProvider(t.Context(), resolveParams{Draft: conn.Input{Provider: "nope"}})
	if err != nil {
		t.Fatalf("resolveProvider(unknown provider): %v", err)
	}
	if len(res.FieldErrors) != 1 || res.FieldErrors[0].Reason != conn.ProblemUnknownProvider {
		t.Errorf("resolveProvider(unknown provider) field errors = %+v, want one %s",
			res.FieldErrors, conn.ProblemUnknownProvider)
	}
	_, err = a.resolveProvider(t.Context(), resolveParams{Draft: conn.Input{Provider: "minio",
		Settings: json.RawMessage(`{"bogus":true}`)}})
	if rpc.AsError(err).Kind() != rpc.KindInvalidParams {
		t.Errorf("resolveProvider(unknown setting) = %v, want %s", err, rpc.KindInvalidParams)
	}
}

func TestListProvidersDescribesForms(t *testing.T) {
	a := newConnApp(t)
	list, err := a.listProviders(t.Context(), rpc.Empty{})
	if err != nil {
		t.Fatalf("listProviders: %v", err)
	}
	if len(list.Items) == 0 {
		t.Fatal("listProviders() = no items, want some")
	}
	raw, err := json.Marshal(list.Items[0])
	if err != nil {
		t.Fatalf("json.Marshal(provider descriptor): %v", err)
	}
	type field struct {
		ID      string          `json:"id"`
		Derived *source.Derived `json:"derived"`
	}
	var d struct {
		ID   string      `json:"id"`
		Kind string      `json:"kind"`
		Name source.Text `json:"name"`
		Form []field     `json:"form"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", raw, err)
	}
	i := slices.IndexFunc(d.Form, func(f field) bool { return f.ID == "endpoint" })
	if d.Kind != "s3" || d.Name.Key == "" || i < 0 || d.Form[i].Derived == nil {
		t.Errorf("listProviders() first item = %s, want s3 with a name and a derived endpoint", raw)
	}
}

func TestListConnectionsSummarizes(t *testing.T) {
	a := newConnApp(t)
	secret := "s"
	_, err := a.conns.Create(t.Context(), conn.Input{Name: "m", Provider: "minio",
		Settings: json.RawMessage(`{"endpoint":"http://127.0.0.1:19000","accessKeyId":"AK"}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	list, err := a.listConnections(t.Context(), rpc.Empty{})
	if err != nil {
		t.Fatalf("listConnections: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].Summary != "127.0.0.1:19000" || list.LegacyIgnored {
		t.Errorf("listConnections() = %+v, want one connection summarized as 127.0.0.1:19000", list)
	}
}

// A kind other than S3 has a profile too: its matrix, with no params and no
// buckets to probe.
func TestProfileOfOtherKind(t *testing.T) {
	a := newConnApp(t)
	m := a.conns
	pp, err := a.providerProfile(t.Context(), providerParams{Provider: testdir.ID})
	if err != nil {
		t.Fatalf("providerProfile(%s): %v", testdir.ID, err)
	}
	if pp.Kind != testdir.KindID || len(pp.Features) != len(source.Features()) {
		t.Errorf("providerProfile(%s) = %+v, want kind %s with all %d features",
			testdir.ID, pp, testdir.KindID, len(source.Features()))
	}
	c, err := m.Create(t.Context(), conn.Input{Name: "dir", Provider: testdir.ID,
		Settings: json.RawMessage(`{"root":"/tmp"}`)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	cp, err := a.connectionProfile(t.Context(), profileParams{ConnID: c.ID})
	if err != nil {
		t.Fatalf("connectionProfile: %v", err)
	}
	if cp.Provider.ID != testdir.ID {
		t.Errorf("connectionProfile().Provider.ID = %q, want %q", cp.Provider.ID, testdir.ID)
	}
	for _, f := range cp.Features {
		if f.Status != source.StatusUnsupported || f.Params != nil {
			t.Errorf("connectionProfile() feature = %+v, want unsupported with no params", f)
		}
	}
	_, err = a.connectionProfile(t.Context(), profileParams{ConnID: c.ID, Bucket: "b"})
	e := rpc.AsError(err)
	if e.Kind() != rpc.KindNotImplemented || e.Data.Detail != storage.DetailFeatureUnsupported ||
		e.Data.Params[storage.ParamFeature] != string(source.FeatureBuckets) {
		t.Errorf("connectionProfile(bucket b) = %v, want %s/%s of feature %s",
			err, rpc.KindNotImplemented, storage.DetailFeatureUnsupported, source.FeatureBuckets)
	}
}

// The profile says how a connection names places, from the same answer the
// browser methods follow: buckets, paths of a kind with files, or neither.
func TestProfileAddressing(t *testing.T) {
	a := newConnApp(t)
	tests := []struct {
		giveProvider string
		want         source.Addressing
	}{
		{minio.ID, source.AddressingBuckets},
		{ftpserver.ID, source.AddressingPaths},
		{testdir.ID, source.AddressingNone},
	}
	for _, tt := range tests {
		t.Run(tt.giveProvider, func(t *testing.T) {
			got, err := a.providerProfile(t.Context(), providerParams{Provider: tt.giveProvider})
			if err != nil {
				t.Fatalf("providerProfile(%s): %v", tt.giveProvider, err)
			}
			if got.Addressing != tt.want {
				t.Errorf("providerProfile(%s).Addressing = %q, want %q", tt.giveProvider, got.Addressing, tt.want)
			}
		})
	}
	c, err := a.conns.Create(t.Context(), conn.Input{Name: "dir", Provider: testdir.ID,
		Settings: json.RawMessage(`{"root":"/tmp"}`)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if pc, err := a.storage.PerCall(t.Context(), c.ID); err != nil || pc.Addressing() != source.AddressingNone {
		t.Errorf("PerCall(addressing none) = %q, %v, want %q and no error", pc.Addressing(), err,
			source.AddressingNone)
	}
}
