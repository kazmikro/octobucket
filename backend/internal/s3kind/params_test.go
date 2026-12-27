package s3kind_test

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// namespaced is a provider whose endpoint needs a parameter no other
// provider has: everything about it is in its own preset.
type namespaced struct{}

func (namespaced) ID() string               { return "namespaced" }
func (namespaced) Kind() source.KindID      { return s3kind.KindID }
func (namespaced) Matrix() []source.Feature { return nil }
func (namespaced) Quirks() s3kind.Quirks    { return s3kind.Default{} }
func (namespaced) Info() source.Info {
	return source.Info{Name: source.Text{Key: "provider.namespaced.name", Text: "Namespaced"}}
}

func (namespaced) Preset() s3kind.Preset {
	return s3kind.Preset{
		Regions:          []s3kind.Region{{ID: "r1", Name: "One"}},
		DefaultRegion:    "r1",
		EndpointTemplate: "https://{namespace}.{region}.example.com",
		Params: []s3kind.Param{{ID: "namespace", Required: true,
			Label: source.Text{Key: "field.namespaced.namespace", Text: "Namespace"}}},
	}
}

func TestProviderParamOfItsOwn(t *testing.T) {
	p := namespaced{}
	secret := "s"
	draft := func(settings string) source.Draft {
		return source.Draft{Name: "n", Provider: p.ID(), Settings: json.RawMessage(settings),
			Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}}
	}

	form := s3kind.Kind{}.Describe(p)
	if len(form.Fields) == 0 || form.Fields[0].ID != "params.namespace" || !form.Fields[0].Required ||
		form.Fields[0].Label.Key != "field.namespaced.namespace" {
		t.Errorf("Describe() fields = %+v, want the required param first as params.namespace", form.Fields)
	}

	d := draft(`{"params":{"namespace":"ns"},"accessKeyId":"AK"}`)
	if err := (s3kind.Kind{}).Normalize(p, &d, source.SecretRequired); err != nil {
		t.Fatalf("Normalize(%s): %v", d.Settings, err)
	}
	s, _ := s3kind.DecodeSettings(d.Settings)
	if want := "https://ns.r1.example.com"; s.Endpoint != want {
		t.Errorf("Normalize() endpoint = %q, want %q", s.Endpoint, want)
	}

	d = draft(`{"accessKeyId":"AK"}`)
	err := s3kind.Kind{}.Normalize(p, &d, source.SecretRequired)
	if diff := cmp.Diff([]string{"params.namespace/" + source.ProblemFieldRequired}, codes(err)); diff != "" {
		t.Errorf("Normalize(no namespace) problems mismatch (-want +got):\n%s", diff)
	}

	upgraded, changed, err := s3kind.Kind{}.UpgradeSettings(p,
		json.RawMessage(`{"endpoint":"https://ns.r1.example.com","region":"r1","accessKeyId":"AK",`+
			`"namespace":"ns","pathStyle":false}`))
	want := `{"endpoint":"https://ns.r1.example.com","region":"r1","accessKeyId":"AK",` +
		`"params":{"namespace":"ns"},"pathStyle":false}`
	if err != nil || !changed || string(upgraded) != want {
		t.Errorf("UpgradeSettings() = %s, %v, %v, want %s, true", upgraded, changed, err, want)
	}
}
