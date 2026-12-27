// Package s3kind is the S3 kind of storage: the settings of its connections
// (Kind), what an S3 provider offers the connection form (Preset) and how it
// differs from plain S3 (Quirks). The core applies them through these
// interfaces and knows no provider by name.
package s3kind

import (
	"regexp"
	"slices"
	"strings"

	"octobucket/backend/internal/source"
)

// KindID is the kind the S3 providers and the S3 runtime register under.
const KindID source.KindID = "s3"

type Provider interface {
	source.Provider
	Preset() Preset
	Quirks() Quirks
}

// Region names are the providers' own (place names, AWS's region names):
// clients show them as they are.
type Region struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Param is an input of the connection form a provider adds for its
// endpoint template, where "{<ID>}" stands for it (R2: the account ID).
// Its value is kept in Settings.Params under ID.
type Param struct {
	ID    string
	Label source.Text
	// Choices make the param a pick of one of them, the first the default;
	// without them it is text.
	Choices []ParamChoice
	// Required: a text param the endpoint cannot be derived without.
	Required bool
	// Pattern is what the whole value of a text param must match: it goes
	// into the host of the endpoint. Nil takes LabelPattern.
	Pattern *regexp.Regexp
	// Problem is the code of a value that does not match Pattern; ""
	// takes ProblemLabelInvalid.
	Problem string
}

// ParamChoice is one value of a param with choices.
type ParamChoice struct {
	ID string
	// Name is the provider's own, shown as it is.
	Name string
	// Value replaces "{<param ID>}" in the endpoint template.
	Value string
}

// Preset is what the connection form starts from.
type Preset struct {
	// Regions offered in the UI; empty means free-form.
	Regions []Region
	// DefaultRegion is preselected (and used when the user leaves it empty).
	DefaultRegion string
	// EndpointTemplate derives the endpoint from the region ("{region}") and
	// the params ("{<param ID>}"). Empty with EndpointRequired=false means
	// "SDK default" (AWS).
	EndpointTemplate string
	EndpointRequired bool
	PathStyle        bool
	// Params are the provider's own inputs of the endpoint template, in the
	// order of the form.
	Params []Param
	// DerivedHint tells where a derived endpoint comes from; zero for the
	// region.
	DerivedHint source.Text
	// RegionPattern is what the whole region must match where it goes into
	// the host of the endpoint (the template, the SDK's endpoint). Nil
	// takes LabelPattern.
	RegionPattern *regexp.Regexp
}

// LabelPattern is a value that can stand in a host name as a part of one
// label: lower-case letters, digits and inner hyphens, as AWS region names.
var LabelPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// EndpointMode is how the form gets the endpoint.
type EndpointMode string

const (
	// EndpointDerived derives the endpoint from the region (and the params);
	// the user may override it.
	EndpointDerived EndpointMode = "derived"
	// EndpointRequired leaves the endpoint for the user to enter.
	EndpointRequired EndpointMode = "required"
	// EndpointSDKDefault takes an empty endpoint as the SDK's endpoint for the
	// region.
	EndpointSDKDefault EndpointMode = "sdkDefault"
)

// Mode is how the form gets the endpoint of the preset.
func (p Preset) Mode() EndpointMode {
	switch {
	case p.EndpointTemplate != "":
		return EndpointDerived
	case p.EndpointRequired:
		return EndpointRequired
	}
	return EndpointSDKDefault
}

// EndpointFor derives the endpoint from the template, the region and the
// values of the params ("" if there is no template, no region, a required
// param has no value or a value does not fit its pattern). A param with
// choices without a value takes its first choice. The result is checked
// against the template as well: only its placeholders may differ, each
// replaced by a host label part or one of the param's choices.
func (p Preset) EndpointFor(region string, params map[string]string) string {
	if p.EndpointTemplate == "" || region == "" || !p.regionValid(region) {
		return ""
	}
	e := strings.ReplaceAll(p.EndpointTemplate, "{region}", region)
	for _, pa := range p.Params {
		v, ok := pa.substitute(params[pa.ID])
		if !ok {
			return ""
		}
		e = strings.ReplaceAll(e, "{"+pa.ID+"}", v)
	}
	if !p.templateShape().MatchString(e) {
		return ""
	}
	return e
}

func (p Preset) regionValid(region string) bool {
	re := p.RegionPattern
	if re == nil {
		re = LabelPattern
	}
	return re.MatchString(region)
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

// templateShape matches every endpoint the template can become: its text
// as it is, the region and text params as host label parts, a param with
// choices as one of their values.
func (p Preset) templateShape() *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, m := range placeholder.FindAllStringSubmatchIndex(p.EndpointTemplate, -1) {
		b.WriteString(regexp.QuoteMeta(p.EndpointTemplate[last:m[0]]))
		last = m[1]
		id := p.EndpointTemplate[m[2]:m[3]]
		i := slices.IndexFunc(p.Params, func(pa Param) bool { return pa.ID == id })
		if i < 0 || len(p.Params[i].Choices) == 0 {
			b.WriteString(`[a-z0-9-]+`)
			continue
		}
		values := make([]string, 0, len(p.Params[i].Choices))
		for _, c := range p.Params[i].Choices {
			values = append(values, regexp.QuoteMeta(c.Value))
		}
		b.WriteString("(?:" + strings.Join(values, "|") + ")")
	}
	b.WriteString(regexp.QuoteMeta(p.EndpointTemplate[last:]))
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

// substitute is what replaces the param in the endpoint template for the
// value v; false when the param cannot take v.
func (pa Param) substitute(v string) (string, bool) {
	if len(pa.Choices) == 0 {
		if v == "" {
			return v, !pa.Required
		}
		return v, pa.valid(v)
	}
	if v == "" {
		return pa.Choices[0].Value, true
	}
	for _, c := range pa.Choices {
		if c.ID == v {
			return c.Value, true
		}
	}
	return "", false
}

func (pa Param) valid(v string) bool {
	re := pa.Pattern
	if re == nil {
		re = LabelPattern
	}
	return re.MatchString(v)
}

func (pa Param) problem() string {
	if pa.Problem != "" {
		return pa.Problem
	}
	return ProblemLabelInvalid
}

// Lookup returns the S3 provider registered under id.
func Lookup(reg *source.Registry, id string) (Provider, bool) {
	p, ok := reg.Provider(id)
	if !ok {
		return nil, false
	}
	sp, ok := p.(Provider)
	return sp, ok
}

// QuirksOf returns the quirks of the provider registered under id; plain S3
// for an unknown one.
func QuirksOf(reg *source.Registry, id string) Quirks {
	if p, ok := Lookup(reg, id); ok {
		return p.Quirks()
	}
	return Default{}
}
