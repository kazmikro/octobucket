package source

import (
	"encoding/json"
	"slices"
)

// Warning is something valid settings expose that the user may not expect
// (credentials and data unencrypted on the way): a code a client shows by the
// field it is about.
type Warning struct {
	Code  string `json:"code"`
	Field string `json:"field,omitempty"`
	// NeedsAck: a connection with these settings is saved only when the
	// draft names the code in Acknowledged.
	NeedsAck bool `json:"needsAck,omitempty"`
}

// WarningsKind is a kind whose settings can carry warnings.
type WarningsKind interface {
	// Warnings of normalized settings.
	Warnings(p Provider, settings json.RawMessage) []Warning
	// WarningCodes are every code Warnings can give, for the test that each
	// has a text in the clients.
	WarningCodes() []string
}

// Warnings of normalized settings of the provider's kind; none for a kind
// without them.
func (r *Registry) Warnings(p Provider, settings json.RawMessage) []Warning {
	wk, ok := r.kinds[p.Kind()].(WarningsKind)
	if !ok {
		return nil
	}
	return wk.Warnings(p, settings)
}

func (r *Registry) WarningCodes() []string {
	var out []string
	for _, id := range r.kindOrder {
		if wk, ok := r.kinds[id].(WarningsKind); ok {
			out = append(out, wk.WarningCodes()...)
		}
	}
	return out
}

// Unacknowledged are the warnings that need an acknowledgement the draft
// does not give.
func Unacknowledged(ws []Warning, acknowledged []string) []Warning {
	var out []Warning
	for _, w := range ws {
		if w.NeedsAck && !slices.Contains(acknowledged, w.Code) {
			out = append(out, w)
		}
	}
	return out
}
