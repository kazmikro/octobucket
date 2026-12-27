// Package source holds what all kinds of storage share: the kinds, the
// providers and the registry that lists them. It knows no provider, no kind
// and no storage protocol.
package source

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
)

// KindID names a kind of storage: the protocol a provider is reached by.
type KindID string

// Provider is one service the user can connect to.
type Provider interface {
	ID() string
	Kind() KindID
	Info() Info
	// Matrix is what the provider's documentation says of every feature of
	// the vocabulary, in any order.
	Matrix() []Feature
}

// Registry lists the kinds and the providers, in the order the UI offers
// them, and the runtimes of the kinds: attached, or built by Start from
// their factories.
type Registry struct {
	kinds     map[KindID]Kind
	kindOrder []KindID
	providers []Provider
	byID      map[string]Provider

	mu        sync.RWMutex
	runtimes  map[KindID]Runtime
	factories map[KindID]RuntimeFactory
	started   bool
}

// NewRegistry checks that every kind is there once and that every provider
// has an id of its own, a registered kind and a valid matrix.
func NewRegistry(kinds []Kind, providers ...Provider) (*Registry, error) {
	r := &Registry{
		kinds:     make(map[KindID]Kind, len(kinds)),
		providers: slices.Clone(providers),
		byID:      make(map[string]Provider, len(providers)),
		runtimes:  make(map[KindID]Runtime, len(kinds)),
		factories: make(map[KindID]RuntimeFactory, len(kinds)),
	}
	for _, k := range kinds {
		if _, dup := r.kinds[k.ID()]; dup || k.ID() == "" {
			return nil, fmt.Errorf("kind %q registered twice or without id", k.ID())
		}
		r.kinds[k.ID()] = k
		r.kindOrder = append(r.kindOrder, k.ID())
	}
	for _, p := range providers {
		id := p.ID()
		switch {
		case id == "":
			return nil, errors.New("provider without id")
		case r.kinds[p.Kind()] == nil:
			return nil, fmt.Errorf("provider %s: unknown kind %q", id, p.Kind())
		}
		if err := checkMatrix(p.Matrix()); err != nil {
			return nil, fmt.Errorf("provider %s: matrix: %w", id, err)
		}
		if _, dup := r.byID[id]; dup {
			return nil, fmt.Errorf("provider %s registered twice", id)
		}
		r.byID[id] = p
	}
	return r, nil
}

func (r *Registry) Providers() []Provider { return slices.Clone(r.providers) }

func (r *Registry) Provider(id string) (Provider, bool) {
	p, ok := r.byID[id]
	return p, ok
}

func (r *Registry) Kind(id KindID) (Kind, bool) {
	k, ok := r.kinds[id]
	return k, ok
}

// Matrix returns the provider's matrix in display order.
func (r *Registry) Matrix(id string) ([]Feature, bool) {
	p, ok := r.byID[id]
	if !ok {
		return nil, false
	}
	return orderMatrix(p.Matrix()), true
}

// Descriptor describes a registered provider to clients.
func (r *Registry) Descriptor(id string) (Descriptor, bool) {
	p, ok := r.byID[id]
	if !ok {
		return Descriptor{}, false
	}
	info := p.Info()
	d := Descriptor{
		ID: p.ID(), Kind: p.Kind(),
		Name: info.Name, Hint: info.Hint, Badge: info.Badge, KeysURL: info.KeysURL,
	}
	f := r.kinds[p.Kind()].Describe(p)
	d.Form, d.Sections = f.Fields, f.Sections
	return d, true
}

// Descriptors describes the providers in the order the UI offers them.
func (r *Registry) Descriptors() []Descriptor {
	out := make([]Descriptor, 0, len(r.providers))
	for _, p := range r.providers {
		d, _ := r.Descriptor(p.ID())
		out = append(out, d)
	}
	return out
}

// SetRuntime attaches the runtime of a registered kind, replacing any
// attached before.
func (r *Registry) SetRuntime(k KindID, rt Runtime) error {
	if r.kinds[k] == nil {
		return fmt.Errorf("unknown kind %q", k)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runtimes[k] = rt
	return nil
}

// SetRuntimeFactory sets how Start builds the runtime of a registered kind.
func (r *Registry) SetRuntimeFactory(k KindID, f RuntimeFactory) error {
	if r.kinds[k] == nil {
		return fmt.Errorf("unknown kind %q", k)
	}
	if f == nil {
		return fmt.Errorf("kind %q: no factory", k)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started {
		return fmt.Errorf("kind %q: the runtimes have started", k)
	}
	r.factories[k] = f
	return nil
}

// Start builds the runtime of every kind that has a factory, in the order
// the kinds were registered, with env (its Registry set to r): Runtime and
// Runtimes answer them after it. A kind with a runtime attached already
// cannot also have a factory. It runs once; when a factory fails, the
// runtimes built before it are closed and none is attached.
func (r *Registry) Start(env Env) error {
	env.Registry = r
	factories, err := r.startOnce()
	if err != nil {
		return err
	}
	built := make(map[KindID]Runtime, len(factories))
	for _, kf := range factories {
		rt, err := kf.factory(env)
		if err == nil && rt == nil {
			err = errors.New("no runtime")
		}
		if err != nil {
			return errors.Join(fmt.Errorf("start the runtime of kind %q: %w", kf.kind, err), closeAll(built))
		}
		built[kf.kind] = rt
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	maps.Copy(r.runtimes, built)
	return nil
}

type kindFactory struct {
	kind    KindID
	factory RuntimeFactory
}

// startOnce marks the registry started and returns its factories in the
// order of the kinds; the factories run outside the lock, so that they may
// read the registry.
func (r *Registry) startOnce() ([]kindFactory, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started {
		return nil, errors.New("the runtimes have started already")
	}
	r.started = true
	var out []kindFactory
	for _, k := range r.kindOrder {
		f, ok := r.factories[k]
		if !ok {
			continue
		}
		if _, attached := r.runtimes[k]; attached {
			return nil, fmt.Errorf("kind %q has a runtime and a factory", k)
		}
		out = append(out, kindFactory{kind: k, factory: f})
	}
	return out, nil
}

// Forget tells every runtime that keeps something per connection
// (Forgetter) that the connection changed or is gone.
func (r *Registry) Forget(connID string) {
	for _, kr := range r.Runtimes() {
		if f, ok := kr.Runtime.(Forgetter); ok {
			f.Forget(connID)
		}
	}
}

// Close closes the attached runtimes that hold resources (io.Closer).
func (r *Registry) Close() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return closeAll(r.runtimes)
}

func closeAll(runtimes map[KindID]Runtime) error {
	var errs []error
	for _, rt := range runtimes {
		if c, ok := rt.(io.Closer); ok {
			errs = append(errs, c.Close())
		}
	}
	return errors.Join(errs...)
}

// KindRuntime is the runtime attached to a kind.
type KindRuntime struct {
	Kind    KindID
	Runtime Runtime
}

// Runtimes are the attached runtimes in the order their kinds were
// registered.
func (r *Registry) Runtimes() []KindRuntime {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]KindRuntime, 0, len(r.runtimes))
	for _, k := range r.kindOrder {
		if rt, ok := r.runtimes[k]; ok {
			out = append(out, KindRuntime{Kind: k, Runtime: rt})
		}
	}
	return out
}

func (r *Registry) Runtime(k KindID) (Runtime, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, ok := r.runtimes[k]
	return rt, ok
}
