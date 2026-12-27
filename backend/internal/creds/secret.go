package creds

import "log/slog"

const redacted = "REDACTED"

// Secret is a credential value that cannot leak by accident: formatting,
// logging or marshaling it yields a placeholder. Reveal is the only way to
// the value.
type Secret struct {
	value string
}

var _ slog.LogValuer = Secret{}

func NewSecret(value string) Secret { return Secret{value: value} }

func (s Secret) Reveal() string { return s.value }

func (s Secret) IsEmpty() bool { return s.value == "" }

func (Secret) String() string { return redacted }

func (Secret) GoString() string { return redacted }

func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }
