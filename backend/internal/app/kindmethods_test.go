package app

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

type methodKind struct{ id source.KindID }

func (k methodKind) ID() source.KindID                                               { return k.id }
func (methodKind) SecretNames() []string                                             { return nil }
func (methodKind) Describe(source.Provider) source.Form                              { return source.Form{} }
func (methodKind) Normalize(source.Provider, *source.Draft, source.SecretMode) error { return nil }
func (methodKind) Summary(source.Provider, json.RawMessage) string                   { return "" }
func (methodKind) StorageKey(source.Provider, json.RawMessage) string                { return "" }
func (methodKind) StorageRoot(source.Provider, json.RawMessage) string               { return "" }
func (methodKind) NormalizePrefix(p string) (string, error)                          { return p, nil }

type methodProvider struct {
	id   string
	kind source.KindID
}

func (p methodProvider) ID() string          { return p.id }
func (p methodProvider) Kind() source.KindID { return p.kind }
func (methodProvider) Info() source.Info     { return source.Info{} }

func (methodProvider) Matrix() []source.Feature {
	m := make([]source.Feature, 0, len(source.Features()))
	for _, id := range source.Features() {
		m = append(m, source.Feature{ID: id, Status: source.StatusUnsupported, Reason: source.ReasonNotApplicable})
	}
	return m
}

type plainRuntime struct{}

func (plainRuntime) Test(context.Context, source.Target) (source.TestResult, error) {
	return source.TestResult{}, nil
}

func (plainRuntime) Remote(context.Context, source.Target, source.Location) (source.Remote, error) {
	return source.Remote{}, nil
}

// methodsRuntime brings methods whose handlers answer "handled by <kind>".
type methodsRuntime struct {
	plainRuntime

	kind  source.KindID
	names []string
}

var errBadParams = rpc.InvalidParamsf("bad params")

func (r methodsRuntime) Methods() []source.Method {
	ms := make([]source.Method, 0, len(r.names))
	for _, n := range r.names {
		ms = append(ms, source.Method{
			Name: n,
			Validate: func(params json.RawMessage) error {
				if strings.Contains(string(params), "bad") {
					return errBadParams
				}
				return nil
			},
			Handler: func(context.Context, json.RawMessage) (any, error) {
				return "handled by " + string(r.kind), nil
			},
		})
	}
	return ms
}

func (r methodsRuntime) Refuse(connName string) error {
	return rpc.Errorf(rpc.KindNotImplemented, "%s refuses %q", r.kind, connName)
}

type fakeSaved map[string]conn.Connection

func (f fakeSaved) Get(id string) (conn.Connection, error) {
	c, ok := f[id]
	if !ok {
		return conn.Connection{}, rpc.Errorf(rpc.KindNotFound, "connection %s not found", id)
	}
	return c, nil
}

// methodsRegistry has the kinds "own" and "other", "own" with its methods
// when names are given, and a connection of each kind ("o", "x") and one of
// a provider no longer registered ("lost").
func methodsRegistry(t *testing.T, own, other []string) (*source.Registry, fakeSaved) {
	t.Helper()
	reg, err := source.NewRegistry([]source.Kind{methodKind{"own"}, methodKind{"other"}, methodKind{"bare"}},
		methodProvider{id: "po", kind: "own"}, methodProvider{id: "px", kind: "other"})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	set := func(k source.KindID, rt source.Runtime) {
		if err := reg.SetRuntime(k, rt); err != nil {
			t.Fatalf("SetRuntime(%s): %v", k, err)
		}
	}
	set("own", methodsRuntime{kind: "own", names: own})
	set("bare", plainRuntime{})
	if other != nil {
		set("other", methodsRuntime{kind: "other", names: other})
	}
	return reg, fakeSaved{
		"o":    {ID: "o", Name: "mine", Provider: "po"},
		"x":    {ID: "x", Name: "theirs", Provider: "px"},
		"lost": {ID: "lost", Name: "lost one", Provider: "gone"},
	}
}

func TestKindMethodGuard(t *testing.T) {
	reg, saved := methodsRegistry(t, []string{"own.do"}, nil)
	own, _ := reg.Runtime("own")
	rt, _ := own.(source.MethodsRuntime)
	m := rt.Methods()[0]
	noValidate := m
	noValidate.Validate = nil
	tests := []struct {
		name       string
		giveMethod source.Method
		giveParams string
		want       any
		wantErr    string
	}{
		{"a connection of the kind", m, `{"connectionId":"o"}`, "handled by own", ""},
		{"a connection of another kind", m, `{"connectionId":"x"}`, nil,
			`notImplemented: own refuses "theirs"`},
		{"a provider no longer registered", m, `{"connectionId":"lost"}`, nil,
			`notImplemented: own refuses "lost one"`},
		{"an unknown connection", m, `{"connectionId":"none"}`, nil,
			"notFound: connection none not found"},
		{"no connectionId", m, `{"bucket":"b"}`, "handled by own", ""},
		{"no params", m, ``, "handled by own", ""},
		{"a connectionId that is no string", m, `{"connectionId":1}`, "handled by own", ""},
		{"bad params before another kind is refused", m, `{"connectionId":"x","bad":1}`, nil,
			"invalidParams: bad params"},
		{"without Validate, another kind is refused first", noValidate, `{"connectionId":"x","bad":1}`, nil,
			`notImplemented: own refuses "theirs"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := kindMethod("own", rt, tt.giveMethod, reg, saved, nil)
			got, err := h(t.Context(), json.RawMessage(tt.giveParams))
			if gotErr := errorText(err); gotErr != tt.wantErr || got != tt.want {
				t.Errorf("handler(%s) = %v, %q; want %v, %q", tt.giveParams, got, gotErr, tt.want, tt.wantErr)
			}
		})
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	e := rpc.AsError(err)
	return e.Kind() + ": " + e.Message
}

func TestRegisterKindMethods(t *testing.T) {
	tests := []struct {
		name      string
		giveOwn   []string
		giveOther []string
		want      []string
		wantErr   string
	}{
		{name: "the methods of every kind", giveOwn: []string{"own.a", "own.b"}, giveOther: []string{"other.c"},
			want: []string{"core.method", "other.c", "own.a", "own.b"}},
		{name: "a name of the core", giveOwn: []string{"core.method"},
			wantErr: "kind own: method core.method is a method of the core"},
		{name: "a name of another kind", giveOwn: []string{"x.same"}, giveOther: []string{"x.same"},
			wantErr: "kind other: method x.same is a method of kind own"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg, saved := methodsRegistry(t, tt.giveOwn, tt.giveOther)
			srv := rpc.NewServer(io.Discard)
			srv.Handle("core.method", rpc.Typed(func(context.Context, rpc.Empty) (rpc.Empty, error) {
				return rpc.Empty{}, nil
			}))
			err := registerKindMethods(srv, reg, saved, nil)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("registerKindMethods() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("registerKindMethods(): %v", err)
			}
			if got := srv.Methods(); !slices.Equal(got, tt.want) {
				t.Errorf("methods = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewFailsOnAClash(t *testing.T) {
	reg, err := source.NewRegistry([]source.Kind{methodKind{"own"}},
		methodProvider{id: "po", kind: "own"})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := reg.SetRuntime("own", methodsRuntime{kind: "own", names: []string{"bucket.list"}}); err != nil {
		t.Fatalf("SetRuntime(own): %v", err)
	}
	_, err = New(rpc.NewServer(io.Discard), Config{
		ConfigDir: t.TempDir(), Providers: reg, Keyring: "memory", Debug: true,
	})
	want := "kind own: method bucket.list is a method of the core"
	if err == nil || err.Error() != want {
		t.Errorf("New() error = %v, want %q", err, want)
	}
}
