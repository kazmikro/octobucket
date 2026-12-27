package creds

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestRedactorCleansEveryPartOfARecord(t *testing.T) {
	const secret = "wJalrXUtnFEMI/K7MDENG"
	r := NewRedactor()
	store := Tracked(NewMemory(), r)
	if err := store.Set(t.Context(), ConnectionScope("c1"), "secret", NewSecret(secret)); err != nil {
		t.Fatalf("Set(): %v", err)
	}
	var out bytes.Buffer
	log := slog.New(r.Handler(slog.NewJSONHandler(&out, nil))).With("bound", "token="+secret)

	log.Info("request failed for "+secret,
		"err", fmt.Errorf("sign: %w", errors.New("bad secret "+secret)),
		"url", "https://host/?key="+secret,
		slog.Group("request", "header", "Authorization: "+secret),
		"count", 3,
	)

	got := out.String()
	if strings.Contains(got, secret) {
		t.Errorf("log = %s, want the secret redacted", got)
	}
	for _, want := range []string{"request failed for REDACTED", "bad secret REDACTED", `"count":3`} {
		if !strings.Contains(got, want) {
			t.Errorf("log = %s, want it to contain %q", got, want)
		}
	}
}

func TestRedactorLearnsSecretsReadFromTheStore(t *testing.T) {
	const secret = "0123456789abcdef"
	mem := NewMemory()
	if err := mem.Set(t.Context(), KeyScope("k1"), "material", NewSecret(secret)); err != nil {
		t.Fatalf("Set(): %v", err)
	}
	r := NewRedactor()
	if got := r.Redact("x " + secret); !strings.Contains(got, secret) {
		t.Fatalf("Redact() before the read = %q, want the value it never saw kept", got)
	}
	if _, err := Tracked(mem, r).Get(t.Context(), KeyScope("k1"), "material"); err != nil {
		t.Fatalf("Get(): %v", err)
	}
	if got := r.Redact("x " + secret); got != "x REDACTED" {
		t.Errorf("Redact() after the read = %q, want %q", got, "x REDACTED")
	}
}

func TestRedactorLeavesShortValuesAlone(t *testing.T) {
	r := NewRedactor()
	r.Add(NewSecret("s"))
	r.Add(NewSecret(""))
	if got := r.Redact("status: success"); got != "status: success" {
		t.Errorf("Redact(%q) = %q, want it unchanged", "status: success", got)
	}
}

func TestRedactorRemovesThePartsOfAJSONSecret(t *testing.T) {
	const (
		access  = "sl.access-0123456789"
		refresh = "refresh-abcdefghij"
	)
	r := NewRedactor()
	r.Add(NewSecret(`{"access_token":"` + access + `","token_type":"bearer","refresh_token":"` + refresh +
		`","expiry":"2026-11-22T12:00:00Z","nested":{"id":"nested-secret-1"}}`))
	tests := []struct {
		give string
		want string
	}{
		{give: "Authorization: Bearer " + access, want: "Authorization: Bearer REDACTED"},
		{give: "refresh_token=" + refresh + "&grant_type=refresh_token",
			want: "refresh_token=REDACTED&grant_type=refresh_token"},
		{give: "id nested-secret-1", want: "id REDACTED"},
		{give: "token_type bearer", want: "token_type bearer"},
	}
	for _, tt := range tests {
		if got := r.Redact(tt.give); got != tt.want {
			t.Errorf("Redact(%q) = %q, want %q", tt.give, got, tt.want)
		}
	}
}
