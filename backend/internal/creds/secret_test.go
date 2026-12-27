package creds

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestSecretNeverPrintsItsValue(t *testing.T) {
	const value = "top-secret-value"
	s := NewSecret(value)
	type holder struct {
		Key Secret `json:"key"`
	}
	marshaled, err := json.Marshal(holder{Key: s})
	if err != nil {
		t.Fatalf("json.Marshal(): %v", err)
	}
	var logged bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logged, nil))
	log.Info("secret", "key", s, "holder", holder{Key: s})

	tests := []struct {
		name string
		give string
	}{
		{name: "%v", give: fmt.Sprintf("%v", s)},
		{name: "%s", give: fmt.Sprintf("%s", s)},
		{name: "%q", give: fmt.Sprintf("%q", s)},
		{name: "%#v", give: fmt.Sprintf("%#v", s)},
		{name: "%+v in a struct", give: fmt.Sprintf("%+v", holder{Key: s})},
		{name: "%v of a pointer", give: fmt.Sprintf("%v", &holder{Key: s})},
		{name: "json", give: string(marshaled)},
		{name: "slog", give: logged.String()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if strings.Contains(tt.give, value) {
				t.Errorf("printed as %s, want the value hidden", tt.give)
			}
		})
	}
	if s.Reveal() != value {
		t.Errorf("Reveal() = %q, want %q", s.Reveal(), value)
	}
}
