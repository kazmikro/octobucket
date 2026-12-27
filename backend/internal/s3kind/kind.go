package s3kind

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Settings are stored in Connection.Settings.
type Settings struct {
	// Endpoint is empty for the SDK's endpoint of the region (AWS).
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	AccessKeyID string `json:"accessKeyId"`
	// Params are the values of the provider's params (Preset.Params) by
	// their ID; a param without a value is left out.
	Params    map[string]string `json:"params,omitempty"`
	PathStyle bool              `json:"pathStyle"`
	// CACert holds PEM certificates trusted in addition to the system roots.
	CACert      string `json:"caCert,omitempty"`
	InsecureTLS bool   `json:"insecureTls,omitempty"`
}

// draftSettings are Settings as a client sends them: a missing pathStyle
// takes the provider's default.
type draftSettings struct {
	Endpoint    string            `json:"endpoint"`
	Region      string            `json:"region"`
	AccessKeyID string            `json:"accessKeyId"`
	Params      map[string]string `json:"params"`
	PathStyle   *bool             `json:"pathStyle"`
	CACert      string            `json:"caCert"`
	InsecureTLS bool              `json:"insecureTls"`
}

// Names of the secrets of an S3 connection.
const (
	SecretAccessKey = "secretAccessKey"
	SessionToken    = "sessionToken"
)

type Secrets struct {
	SecretAccessKey creds.Secret
	SessionToken    creds.Secret
}

// SecretsOf picks the S3 secrets out of a connection's secrets.
func SecretsOf(m map[string]creds.Secret) Secrets {
	return Secrets{SecretAccessKey: m[SecretAccessKey], SessionToken: m[SessionToken]}
}

// Problems of the settings of a connection. They reach clients as error
// details (data.field names the setting) and in provider.resolve.
const (
	ProblemEndpointRequired  = "endpointRequired"
	ProblemEndpointNotHTTP   = "endpointNotHttp"
	ProblemAccessKeyRequired = "accessKeyIdRequired"
	ProblemSecretRequired    = "secretAccessKeyRequired"
	// ProblemRegionInvalid is a region that would go into the endpoint's
	// host and does not match the preset's RegionPattern.
	ProblemRegionInvalid = "regionInvalid"
	// ProblemLabelInvalid is the value of a param that does not match its
	// Pattern, where the param names no problem of its own.
	ProblemLabelInvalid = "hostLabelInvalid"
	// ProblemEndpointNotDerived: the values fit their patterns, yet the
	// endpoint made of them is not of the template's shape.
	ProblemEndpointNotDerived = "endpointNotDerived"
)

func Problems() []string {
	return []string{
		ProblemEndpointRequired, ProblemEndpointNotHTTP, ProblemAccessKeyRequired,
		ProblemSecretRequired, ProblemRegionInvalid, ProblemLabelInvalid, ProblemEndpointNotDerived,
	}
}

// ParamField is the field of the form and of problems that holds the value
// of a provider's param: settings.params[id].
func ParamField(id string) string { return "params." + id }

// DecodeSettings reads the settings of a saved (normalized) connection.
func DecodeSettings(raw json.RawMessage) (Settings, error) {
	var s Settings
	if len(raw) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return Settings{}, fmt.Errorf("S3 settings: %w", err)
	}
	return s, nil
}

type Kind struct{}

var (
	_ source.Kind       = Kind{}
	_ source.ParamsKind = Kind{}
)

func (Kind) ID() source.KindID { return KindID }

func (Kind) SecretNames() []string { return []string{SecretAccessKey, SessionToken} }

// Problems are the codes the kind sends, for the test that every code has a
// text in the clients.
func (Kind) Problems() []string { return append(Problems(), BucketNameProblems()...) }

func (Kind) Normalize(p source.Provider, d *source.Draft, mode source.SecretMode) error {
	sp, ok := p.(Provider)
	if !ok {
		return rpc.InvalidParamsf("provider %s is not of the S3 kind", p.ID())
	}
	in, err := decodeDraft(d.Settings)
	if err != nil {
		return err
	}
	pr := sp.Preset()
	for id := range in.Params {
		if !slices.ContainsFunc(pr.Params, func(pa Param) bool { return pa.ID == id }) {
			return rpc.InvalidParamsf("settings: provider %s has no param %q", p.ID(), id)
		}
	}
	s, problems := fillSettings(in, pr)
	problems = append(problems, settingsProblems(s, pr, d, mode)...)

	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	d.Settings = raw
	return errors.Join(problems...)
}

func decodeDraft(raw json.RawMessage) (draftSettings, error) {
	var in draftSettings
	if len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return draftSettings{}, rpc.InvalidParamsf("settings: %v", err)
		}
	}
	return in, nil
}

func fillSettings(in draftSettings, pr Preset) (Settings, []error) {
	s := Settings{
		Endpoint:    strings.TrimRight(strings.TrimSpace(in.Endpoint), "/"),
		Region:      strings.TrimSpace(in.Region),
		AccessKeyID: strings.TrimSpace(in.AccessKeyID),
		PathStyle:   pr.PathStyle,
		CACert:      strings.TrimSpace(in.CACert),
		InsecureTLS: in.InsecureTLS,
	}
	if in.PathStyle != nil {
		s.PathStyle = *in.PathStyle
	}
	if s.Region == "" {
		s.Region = pr.DefaultRegion
	}
	deriving := s.Endpoint == ""
	var problems []error
	s.Params, problems = fillParams(in.Params, pr, deriving)
	// Where the endpoint is left empty, the region goes into its host: of
	// the template, or of the SDK's endpoint.
	if deriving && pr.Mode() != EndpointRequired && s.Region != "" && !pr.regionValid(s.Region) {
		problems = append(problems, rpc.Problemf("region", ProblemRegionInvalid,
			"region %q is not a host label", s.Region))
	}
	if deriving {
		s.Endpoint = pr.EndpointFor(s.Region, s.Params)
		if s.Endpoint == "" && pr.Mode() == EndpointDerived && len(problems) == 0 {
			problems = append(problems, rpc.Problemf("endpoint", ProblemEndpointNotDerived,
				"endpoint cannot be derived from the region and params"))
		}
	}
	return s, problems
}

// fillParams trims the values of the provider's params and gives a param
// with choices its default. A required param is only a problem when the
// endpoint is to be derived of it.
func fillParams(in map[string]string, pr Preset, deriving bool) (map[string]string, []error) {
	var (
		out      map[string]string
		problems []error
	)
	for _, pa := range pr.Params {
		v := strings.TrimSpace(in[pa.ID])
		field := ParamField(pa.ID)
		switch {
		case len(pa.Choices) > 0 && v == "":
			v = pa.Choices[0].ID
		case len(pa.Choices) > 0 && !slices.ContainsFunc(pa.Choices,
			func(c ParamChoice) bool { return c.ID == v }):
			problems = append(problems, rpc.Problemf(field, source.ProblemChoiceUnknown,
				"%s: unknown value %q", pa.ID, v))
		case v == "" && pa.Required && deriving:
			problems = append(problems, rpc.Problemf(field, source.ProblemFieldRequired,
				"%s is required", pa.ID))
		case v != "" && len(pa.Choices) == 0 && !pa.valid(v):
			problems = append(problems, rpc.Problemf(field, pa.problem(),
				"%s: value %q does not fit the endpoint", pa.ID, v))
		}
		if v == "" {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(pr.Params))
		}
		out[pa.ID] = v
	}
	return out, problems
}

func settingsProblems(s Settings, pr Preset, d *source.Draft, mode source.SecretMode) []error {
	var problems []error
	switch {
	case s.Endpoint == "" && pr.EndpointRequired:
		problems = append(problems, rpc.Problemf("endpoint", ProblemEndpointRequired,
			"endpoint is required"))
	case s.Endpoint != "":
		u, err := url.Parse(s.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			problems = append(problems, rpc.Problemf("endpoint", ProblemEndpointNotHTTP,
				"endpoint must be an http(s) URL"))
		}
	}
	if s.AccessKeyID == "" {
		problems = append(problems, rpc.Problemf("accessKeyId", ProblemAccessKeyRequired,
			"access key ID is required"))
	}
	// An empty secret key is one the user did not type: keep the stored one.
	if v, ok := d.Secrets[SecretAccessKey]; ok && (v == nil || *v == "") {
		delete(d.Secrets, SecretAccessKey)
	}
	if _, ok := d.Secrets[SecretAccessKey]; !ok && mode == source.SecretRequired {
		problems = append(problems, rpc.Problemf(SecretAccessKey, ProblemSecretRequired,
			"secret access key is required"))
	}
	if s.CACert != "" {
		if _, err := ParseCACert(s.CACert); err != nil {
			problems = append(problems, rpc.Problemf("caCert", source.ProblemCACertInvalid, "%v", err))
		}
	}
	return problems
}

// Summary is the endpoint's host, or the region where the SDK picks the
// endpoint.
func (Kind) Summary(_ source.Provider, settings json.RawMessage) string {
	s, err := DecodeSettings(settings)
	if err != nil {
		return ""
	}
	if s.Endpoint == "" {
		return s.Region
	}
	if u, err := url.Parse(s.Endpoint); err == nil && u.Host != "" {
		return u.Host
	}
	return s.Endpoint
}

func (Kind) StorageKey(p source.Provider, settings json.RawMessage) string {
	s, err := DecodeSettings(settings)
	if err != nil {
		return ""
	}
	q := Quirks(Default{})
	if sp, ok := p.(Provider); ok {
		q = sp.Quirks()
	}
	return q.BucketNamespace(s.Endpoint)
}

// StorageRoot: a connection reaches every bucket of its storage from the top.
func (Kind) StorageRoot(source.Provider, json.RawMessage) string { return "" }

// ParseCACert parses one or more PEM certificates.
func ParseCACert(pemData string) ([]*x509.Certificate, error) { return source.ParseCACert(pemData) }
