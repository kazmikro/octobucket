package s3kind

import (
	"octobucket/backend/internal/source"
)

// Sections of the S3 form.
const (
	sectionKeys     = "keys"
	sectionAdvanced = "advanced"
)

// endpointExample is the placeholder of an endpoint the user enters.
const endpointExample = "https://s3.example.com"

// Describe is the S3 form: the provider's params, region and endpoint, the
// keys, and the rest folded under "Advanced".
func (Kind) Describe(p source.Provider) source.Form {
	sp, ok := p.(Provider)
	if !ok {
		return source.Form{}
	}
	pr := sp.Preset()
	fields := make([]source.Field, 0, len(pr.Params)+8)
	for _, pa := range pr.Params {
		fields = append(fields, paramField(pa))
	}
	fields = append(fields,
		regionField(pr),
		endpointField(pr),
		source.Field{ID: "accessKeyId", Type: source.FieldText, Required: true,
			Section: sectionKeys, Half: true, Monospace: true,
			Label: source.Text{Key: "field.s3.accessKeyId", Text: "Access Key ID"}},
		source.Field{ID: SecretAccessKey, Type: source.FieldPassword, Secret: true, Required: true,
			Section: sectionKeys, Half: true,
			Label: source.Text{Key: "field.s3.secretAccessKey", Text: "Secret Access Key"}},
		source.Field{ID: SessionToken, Type: source.FieldPassword, Secret: true,
			Section: sectionAdvanced,
			Label:   source.Text{Key: "field.s3.sessionToken", Text: "Session Token"},
			PlaceholderText: &source.Text{Key: "field.s3.sessionToken.placeholder",
				Text: "Only for temporary credentials"},
			Clear: &source.Text{Key: "field.s3.sessionToken.clear",
				Text: "Remove the stored session token"}},
		source.Field{ID: "pathStyle", Type: source.FieldBool, Default: pr.PathStyle,
			Section: sectionAdvanced,
			Label: source.Text{Key: "field.s3.pathStyle",
				Text: "Path-style addressing (endpoint/bucket/key)"}},
		source.Field{ID: "caCert", Type: source.FieldPEM, Section: sectionAdvanced,
			Label: source.Text{Key: "field.s3.caCert", Text: "Custom CA (PEM)"}},
		source.Field{ID: "insecureTls", Type: source.FieldBool, Section: sectionAdvanced,
			Label: source.Text{Key: "field.s3.insecureTls", Text: "Do not verify the TLS certificate"},
			Warning: &source.Text{Key: "field.s3.insecureTls.warning",
				Text: "Anyone between you and the server could read or change your data. " +
					"Prefer adding the server's CA certificate instead."}},
	)
	return source.Form{
		Fields: fields,
		Sections: []source.Section{
			{ID: sectionKeys, Title: source.Text{Key: "section.s3.keys", Text: "Access Keys"}},
			{ID: sectionAdvanced, Collapsed: true, Title: source.Text{Key: "section.s3.advanced",
				Text: "Advanced: session token, addressing, TLS"}},
		},
	}
}

func paramField(pa Param) source.Field {
	f := source.Field{ID: ParamField(pa.ID), Label: pa.Label}
	if len(pa.Choices) == 0 {
		f.Type, f.Required, f.Monospace = source.FieldText, pa.Required, true
		return f
	}
	f.Type, f.Default = source.FieldChoice, pa.Choices[0].ID
	for _, c := range pa.Choices {
		f.Choices = append(f.Choices, source.Choice{ID: c.ID, Label: source.Text{Text: c.Name}})
	}
	return f
}

// regionField offers the preset's regions and takes one typed in:
// providers open regions faster than the list grows.
func regionField(pr Preset) source.Field {
	f := source.Field{ID: "region", Half: true, Default: pr.DefaultRegion,
		Label: source.Text{Key: "field.s3.region", Text: "Region"}}
	if len(pr.Regions) == 0 {
		f.Type, f.Placeholder = source.FieldText, pr.DefaultRegion
		return f
	}
	f.Type, f.Editable = source.FieldChoice, true
	for _, r := range pr.Regions {
		f.Choices = append(f.Choices, source.Choice{ID: r.ID, Label: source.Text{Text: r.ID + " · " + r.Name}})
	}
	return f
}

func endpointField(pr Preset) source.Field {
	f := source.Field{ID: "endpoint", Type: source.FieldURL, Half: true, Monospace: true,
		Label: source.Text{Key: "field.s3.endpoint", Text: "Endpoint"}, Placeholder: endpointExample}
	switch pr.Mode() {
	case EndpointDerived:
		hint := pr.DerivedHint
		if hint.Key == "" {
			hint = source.Text{Key: "field.s3.endpoint.derived", Text: "Filled in from the region."}
		}
		f.Derived = &source.Derived{Hint: hint,
			Edit: source.Text{Key: "field.s3.endpoint.edit", Text: "Edit the endpoint by hand"}}
	case EndpointRequired:
		f.Required = true
	case EndpointSDKDefault:
		f.Placeholder = ""
		f.PlaceholderText = &source.Text{Key: "field.s3.endpoint.sdkDefault",
			Text: "Default for the region"}
	}
	return f
}
