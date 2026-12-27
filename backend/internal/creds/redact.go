package creds

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
)

// minRedacted is the shortest value a Redactor removes: a shorter one would
// also be cut out of ordinary words.
const minRedacted = 8

// Redactor removes known secrets from log records, whatever path brought
// them there: an error text of a library, a URL, a dumped request. Secret
// values that are logged as such already print as a placeholder; this is
// for their copies in plain strings.
type Redactor struct {
	mu      sync.RWMutex
	secrets []string // longest first, so a secret containing another goes whole
}

func NewRedactor() *Redactor { return &Redactor{} }

// Add makes the redactor remove value from now on. A value that is a JSON
// object (an OAuth token: access and refresh token in one secret) is also
// removed in parts: each string in it, as a library may quote one alone.
func (r *Redactor) Add(value Secret) {
	v := value.Reveal()
	if len(v) < minRedacted {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addLocked(v)
	var obj map[string]any
	if json.Unmarshal([]byte(v), &obj) == nil {
		r.addParts(obj)
	}
	slices.SortFunc(r.secrets, func(a, b string) int { return len(b) - len(a) })
}

func (r *Redactor) addParts(v any) {
	switch x := v.(type) {
	case string:
		if len(x) >= minRedacted {
			r.addLocked(x)
		}
	case map[string]any:
		for _, e := range x {
			r.addParts(e)
		}
	case []any:
		for _, e := range x {
			r.addParts(e)
		}
	}
}

func (r *Redactor) addLocked(v string) {
	if !slices.Contains(r.secrets, v) {
		r.secrets = append(r.secrets, v)
	}
}

// Redact returns text without the known secrets.
func (r *Redactor) Redact(text string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, s := range r.secrets {
		if strings.Contains(text, s) {
			text = strings.ReplaceAll(text, s, redacted)
		}
	}
	return text
}

// Handler wraps next so that every record passes through Redact.
func (r *Redactor) Handler(next slog.Handler) slog.Handler {
	return redactingHandler{r: r, next: next}
}

type redactingHandler struct {
	r    *Redactor
	next slog.Handler
}

var _ slog.Handler = redactingHandler{}

func (h redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h redactingHandler) Handle(ctx context.Context, rec slog.Record) error {
	clean := slog.NewRecord(rec.Time, rec.Level, h.r.Redact(rec.Message), rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(h.attr(a))
		return true
	})
	return h.next.Handle(ctx, clean)
}

func (h redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		clean = append(clean, h.attr(a))
	}
	return redactingHandler{r: h.r, next: h.next.WithAttrs(clean)}
}

func (h redactingHandler) WithGroup(name string) slog.Handler {
	return redactingHandler{r: h.r, next: h.next.WithGroup(name)}
}

func (h redactingHandler) attr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, h.r.Redact(v.String()))
	case slog.KindGroup:
		group := v.Group()
		clean := make([]any, 0, len(group))
		for _, g := range group {
			clean = append(clean, h.attr(g))
		}
		return slog.Group(a.Key, clean...)
	case slog.KindAny:
		// Errors and other values are logged by their text.
		if err, ok := v.Any().(error); ok {
			return slog.String(a.Key, h.r.Redact(err.Error()))
		}
		if s, ok := v.Any().(interface{ String() string }); ok {
			return slog.String(a.Key, h.r.Redact(s.String()))
		}
	}
	return slog.Attr{Key: a.Key, Value: v}
}

// Tracked returns a store that tells r every secret it stores or hands out.
func Tracked(s Store, r *Redactor) Store { return trackedStore{Store: s, r: r} }

type trackedStore struct {
	Store

	r *Redactor
}

func (t trackedStore) Set(ctx context.Context, scope Scope, name string, value Secret) error {
	t.r.Add(value)
	return t.Store.Set(ctx, scope, name, value)
}

func (t trackedStore) Get(ctx context.Context, scope Scope, name string) (Secret, error) {
	v, err := t.Store.Get(ctx, scope, name)
	if err == nil {
		t.r.Add(v)
	}
	return v, err
}
