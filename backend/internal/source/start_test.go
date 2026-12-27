package source

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// startedRuntime records what was done to it, in a log shared by the
// runtimes of one test.
type startedRuntime struct {
	fakeRuntime

	kind KindID
	env  Env
	log  *[]string
}

func (r *startedRuntime) Forget(connID string) {
	*r.log = append(*r.log, "forget "+string(r.kind)+" "+connID)
}

func (r *startedRuntime) Close() error {
	*r.log = append(*r.log, "close "+string(r.kind))
	return nil
}

type noConns struct{}

func (noConns) Saved(string) (Target, error) { return Target{}, nil }

func (noConns) Target(context.Context, string) (Target, error) { return Target{}, nil }

func factoryOf(k KindID, log *[]string) RuntimeFactory {
	return func(env Env) (Runtime, error) {
		*log = append(*log, "build "+string(k))
		return &startedRuntime{kind: k, env: env, log: log}, nil
	}
}

func TestStartBuildsTheRuntimesInTheOrderOfTheKinds(t *testing.T) {
	r, err := NewRegistry([]Kind{fakeKind{id: "b"}, fakeKind{id: "a"}, fakeKind{id: "c"}})
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	var log []string
	for _, k := range []KindID{"c", "b"} {
		if err := r.SetRuntimeFactory(k, factoryOf(k, &log)); err != nil {
			t.Fatalf("SetRuntimeFactory(%s): %v", k, err)
		}
	}
	if err := r.SetRuntimeFactory("x", factoryOf("x", &log)); err == nil {
		t.Error("SetRuntimeFactory(x) = nil error, want an error: unknown kind")
	}
	if err := r.SetRuntimeFactory("a", nil); err == nil {
		t.Error("SetRuntimeFactory(a, nil) = nil error, want an error")
	}
	r.Forget("before")
	if _, ok := r.Runtime("b"); ok || len(log) != 0 {
		t.Fatalf("before Start: Runtime(b) found = %v, log %v, want nothing built", ok, log)
	}

	conns := noConns{}
	if err := r.Start(Env{Conns: conns}); err != nil {
		t.Fatalf("Start(): %v", err)
	}
	if want := []string{"build b", "build c"}; !slices.Equal(log, want) {
		t.Errorf("Start() log = %v, want %v", log, want)
	}
	rt, ok := r.Runtime("c")
	if !ok {
		t.Fatal("Runtime(c) not found after Start")
	}
	if env := rt.(*startedRuntime).env; env.Registry != r || env.Conns != conns {
		t.Errorf("the factory of c got Env %+v, want the registry and the connections", env)
	}
	if _, ok := r.Runtime("a"); ok {
		t.Error("Runtime(a) found, want none: the kind has no factory")
	}

	log = nil
	r.Forget("conn1")
	if want := []string{"forget b conn1", "forget c conn1"}; !slices.Equal(log, want) {
		t.Errorf("Forget() log = %v, want %v", log, want)
	}

	log = nil
	if err := r.Start(Env{}); err == nil {
		t.Error("second Start() = nil error, want an error")
	}
	if err := r.SetRuntimeFactory("a", factoryOf("a", &log)); err == nil {
		t.Error("SetRuntimeFactory(a) after Start = nil error, want an error")
	}
	if len(log) != 0 {
		t.Errorf("after a second Start: log %v, want nothing built", log)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	slices.Sort(log)
	if want := []string{"close b", "close c"}; !slices.Equal(log, want) {
		t.Errorf("Close() log = %v, want %v", log, want)
	}
}

// A failed factory closes what was built before it and leaves no runtime.
func TestStartFails(t *testing.T) {
	r, err := NewRegistry([]Kind{fakeKind{id: "a"}, fakeKind{id: "b"}, fakeKind{id: "c"}})
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	var log []string
	errBroken := errors.New("broken")
	_ = r.SetRuntimeFactory("a", factoryOf("a", &log))
	_ = r.SetRuntimeFactory("b", func(Env) (Runtime, error) { return nil, errBroken })
	_ = r.SetRuntimeFactory("c", factoryOf("c", &log))
	if err := r.Start(Env{}); !errors.Is(err, errBroken) {
		t.Errorf("Start() = %v, want %v", err, errBroken)
	}
	if want := []string{"build a", "close a"}; !slices.Equal(log, want) {
		t.Errorf("Start() log = %v, want %v", log, want)
	}
	if got := r.Runtimes(); len(got) != 0 {
		t.Errorf("Runtimes() = %v, want none", got)
	}
}

// A kind is given its runtime once: attached or from a factory.
func TestStartRefusesAnAttachedRuntimeWithAFactory(t *testing.T) {
	r, err := NewRegistry(fakeKinds)
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	var log []string
	if err := r.SetRuntime(kindFake, fakeRuntime{}); err != nil {
		t.Fatalf("SetRuntime(): %v", err)
	}
	if err := r.SetRuntimeFactory(kindFake, factoryOf(kindFake, &log)); err != nil {
		t.Fatalf("SetRuntimeFactory(): %v", err)
	}
	if err := r.Start(Env{}); err == nil {
		t.Error("Start() = nil error, want an error: the kind has a runtime already")
	}
	if len(log) != 0 {
		t.Errorf("Start() log = %v, want nothing built", log)
	}
}
