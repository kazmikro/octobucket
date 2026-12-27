package builtin

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// hostileValues would move the endpoint to another host, or to another
// address on it, if they went into the template as they are.
var hostileValues = []string{
	"evil.example/", "evil.example#", "evil.example?", "x@evil.example", "evil.example:443",
	"a.b", "a/b", "a b", "a\tb", "a%2fb", "A", "-a", "a-", "évil", "a\\b",
	strings.Repeat("a", 64), "0123456789abcdef0123456789abcdef.evil.example",
	"0123456789abcdef0123456789abcdef/", "0123456789ABCDEF0123456789ABCDEF",
}

const validAccount = "0123456789abcdef0123456789abcdef"

// problemFields are the fields of the coded problems joined in err.
func problemFields(err error) map[string]string {
	out := map[string]string{}
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, inner := range j.Unwrap() {
				walk(inner)
			}
			return
		}
		var re *rpc.Error
		if errors.As(e, &re) && re.Data != nil {
			out[re.Data.Field] = re.Data.Detail
		}
	}
	if err != nil {
		walk(err)
	}
	return out
}

func validParam(pa s3kind.Param) string {
	if pa.Pattern != nil && pa.Pattern.MatchString(validAccount) {
		return validAccount
	}
	return "abc"
}

// Every value of a preset that goes into the host of the endpoint (the
// region, the text params; the region also where the SDK makes the endpoint)
// is refused unless it is a plain host label part: a value such as
// "evil.example/" would send the signed requests to another host.
func TestEndpointValuesOfEveryPresetAreHostLabels(t *testing.T) {
	secret := "s"
	for _, p := range s3Providers(t) {
		pr := p.Preset()
		if pr.Mode() == s3kind.EndpointRequired {
			continue
		}
		fields := []string{"region"}
		for _, pa := range pr.Params {
			if len(pa.Choices) == 0 {
				fields = append(fields, s3kind.ParamField(pa.ID))
			}
		}
		for _, field := range fields {
			for _, v := range hostileValues {
				settings := map[string]any{"accessKeyId": "AK", "region": pr.DefaultRegion}
				params := map[string]string{}
				for _, pa := range pr.Params {
					if len(pa.Choices) == 0 {
						params[pa.ID] = validParam(pa)
					}
				}
				if field == "region" {
					settings["region"] = v
				} else {
					params[strings.TrimPrefix(field, "params.")] = v
				}
				if len(params) > 0 {
					settings["params"] = params
				}
				raw, _ := json.Marshal(settings)
				d := source.Draft{Name: "n", Provider: p.ID(), Settings: raw,
					Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}}
				err := s3kind.Kind{}.Normalize(p, &d, source.SecretRequired)
				if _, ok := problemFields(err)[field]; !ok {
					t.Errorf("%s: %s = %q: problems %v, want one on %s", p.ID(), field, v,
						problemFields(err), field)
				}
				s, _ := s3kind.DecodeSettings(d.Settings)
				if s.Endpoint != "" {
					t.Errorf("%s: %s = %q: endpoint %q, want none", p.ID(), field, v, s.Endpoint)
				}
			}
		}
		for _, pa := range pr.Params {
			if len(pa.Choices) == 0 {
				continue
			}
			for _, v := range []string{".evil.example", "eu/", "EU"} {
				raw, _ := json.Marshal(map[string]any{"accessKeyId": "AK",
					"params": map[string]string{pa.ID: v}})
				d := source.Draft{Name: "n", Provider: p.ID(), Settings: raw,
					Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}}
				err := s3kind.Kind{}.Normalize(p, &d, source.SecretRequired)
				field := s3kind.ParamField(pa.ID)
				if got := problemFields(err)[field]; got != source.ProblemChoiceUnknown {
					t.Errorf("%s: %s = %q: problem %q, want %s", p.ID(), field, v, got,
						source.ProblemChoiceUnknown)
				}
			}
		}
	}
}

// The valid values still make the endpoints they did.
func TestEndpointValuesOfEveryPresetDerive(t *testing.T) {
	secret := "s"
	for _, p := range s3Providers(t) {
		pr := p.Preset()
		if pr.Mode() != s3kind.EndpointDerived {
			continue
		}
		params := map[string]string{}
		for _, pa := range pr.Params {
			if len(pa.Choices) == 0 {
				params[pa.ID] = validParam(pa)
			}
		}
		raw, _ := json.Marshal(map[string]any{"accessKeyId": "AK", "params": params})
		d := source.Draft{Name: "n", Provider: p.ID(), Settings: raw,
			Secrets: map[string]*string{s3kind.SecretAccessKey: &secret}}
		if err := (s3kind.Kind{}).Normalize(p, &d, source.SecretRequired); err != nil {
			t.Errorf("%s: Normalize() = %v, want no problem", p.ID(), err)
			continue
		}
		s, _ := s3kind.DecodeSettings(d.Settings)
		if !strings.HasPrefix(s.Endpoint, "https://") {
			t.Errorf("%s: endpoint %q, want a derived https endpoint", p.ID(), s.Endpoint)
		}
	}
}
