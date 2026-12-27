package source

// Text is a text a client shows: Key is a stable code it translates, Text
// the English original it falls back to for a key it does not know.
type Text struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

// Info is how a provider presents itself.
type Info struct {
	Name Text
	Hint Text
	// Badge is a short mark (two letters) shown next to the name.
	Badge string
	// KeysURL points to documentation on creating credentials ("" = none).
	KeysURL string
}

// Descriptor is all a client needs to offer a provider and build its
// connection form.
type Descriptor struct {
	ID      string `json:"id"`
	Kind    KindID `json:"kind"`
	Name    Text   `json:"name"`
	Hint    Text   `json:"hint"`
	Badge   string `json:"badge"`
	KeysURL string `json:"keysUrl,omitempty"`
	// Form is the schema the client builds the connection form from.
	Form     []Field   `json:"form"`
	Sections []Section `json:"sections,omitempty"`
}

// Form is the connection form of a provider: its fields in order, and the
// sections some of them are grouped in.
type Form struct {
	Fields   []Field
	Sections []Section
}

// FieldType is how a schema field is edited.
type FieldType string

const (
	FieldText FieldType = "text"
	// FieldNumber is a whole number; Choices hold no meaning for it.
	FieldNumber   FieldType = "number"
	FieldPassword FieldType = "password"
	FieldBool     FieldType = "bool"
	// FieldPath is a local folder.
	FieldPath FieldType = "path"
	FieldURL  FieldType = "url"
	// FieldPEM is PEM text: certificates, or a key where it is Secret.
	FieldPEM    FieldType = "pem"
	FieldChoice FieldType = "choice"
	// FieldPin holds a Pin the user accepted after a test; clients show its
	// fingerprint read-only and, with Clear, an action to forget it.
	FieldPin FieldType = "pin"
	// FieldSignIn signs in to the service in the browser (signin.start):
	// its value in the settings is the account signed in as, which clients
	// show; Action labels the button.
	FieldSignIn FieldType = "signIn"
)

// Field is one input of a form built from a schema. Its value goes to
// Draft.Settings under ID, or to Draft.Secrets when Secret is set. An ID
// with dots is a path into the settings: "params.accountId" is the value
// accountId of the object params.
type Field struct {
	ID    string    `json:"id"`
	Type  FieldType `json:"type"`
	Label Text      `json:"label"`
	// Placeholder is an example value, shown as it is; PlaceholderText one
	// to translate. A field has at most one of them.
	Placeholder     string   `json:"placeholder,omitempty"`
	PlaceholderText *Text    `json:"placeholderText,omitempty"`
	Required        bool     `json:"required,omitempty"`
	Secret          bool     `json:"secret,omitempty"`
	Choices         []Choice `json:"choices,omitempty"`
	// Editable lets a choice field take a value typed in that is none of
	// its choices.
	Editable bool `json:"editable,omitempty"`
	Default  any  `json:"default,omitempty"`
	// Section is the ID of the section the field is in; "" for the fields
	// before the first section.
	Section string `json:"section,omitempty"`
	// Half: the field takes half a row where the form is wide enough; two
	// half fields in a row share it.
	Half bool `json:"half,omitempty"`
	// Monospace: the value is a code or an address rather than words.
	Monospace bool `json:"monospace,omitempty"`
	// Derived is set on a field whose value the backend derives from the
	// others while the user has not entered one of their own.
	Derived *Derived `json:"derived,omitempty"`
	// Clear is set on a secret the kind removes when it is sent as "": the
	// label of the choice to remove the stored one. On a pin field: the
	// label of the action that forgets the pin (the field is then not sent).
	Clear *Text `json:"clear,omitempty"`
	// FromFile is set on a secret that may be taken from a local file
	// (Draft.Files): the label of the action that picks the file.
	FromFile *Text `json:"fromFile,omitempty"`
	// Warning is shown while a bool field is on.
	Warning *Text `json:"warning,omitempty"`
	// Action labels the button of a signIn field.
	Action *Text `json:"action,omitempty"`
}

// Derived says how a client shows a derived field: an empty value asks
// provider.resolve to derive it (its settings carry the result), and the
// user may enter one of their own instead.
type Derived struct {
	// Hint is shown under the field while its value is the derived one.
	Hint Text `json:"hint"`
	// Edit is the label of the action that lets the user enter a value.
	Edit Text `json:"edit"`
}

// Choice is one value of a choice field. A Label with an empty key is a
// proper name or a value, shown as it is (region names).
type Choice struct {
	ID    string `json:"id"`
	Label Text   `json:"label"`
}

// Section groups fields under a title. A collapsed section shows only its
// title until the user opens it; it opens by itself for a saved connection
// where one of its fields holds a value other than its default or a stored
// secret.
type Section struct {
	ID        string `json:"id"`
	Title     Text   `json:"title"`
	Collapsed bool   `json:"collapsed,omitempty"`
}

// Texts returns every Text of a descriptor with a key, for translation
// coverage.
func (d Descriptor) Texts() []Text {
	out := []Text{d.Name, d.Hint}
	add := func(ts ...*Text) {
		for _, t := range ts {
			if t != nil && t.Key != "" {
				out = append(out, *t)
			}
		}
	}
	for _, f := range d.Form {
		add(&f.Label, f.PlaceholderText, f.Clear, f.Warning, f.FromFile, f.Action)
		if f.Derived != nil {
			add(&f.Derived.Hint, &f.Derived.Edit)
		}
		for _, c := range f.Choices {
			add(&c.Label)
		}
	}
	for _, s := range d.Sections {
		add(&s.Title)
	}
	return out
}
