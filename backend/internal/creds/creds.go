// Package creds stores secrets (connection credentials, encryption keys) in
// the desktop keyring via the Secret Service API (KWallet, GNOME Keyring);
// Memory and File stand in for the keyring in tests. Outside tests nothing
// secret is written to config files, and nothing to logs: a Secret prints as
// a placeholder, and a Redactor removes its copies from log records.
package creds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"sync"

	keyring "github.com/zalando/go-keyring"
)

// Service is the Secret Service "service" attribute for all entries.
const Service = "octobucket"

// ErrNotFound is returned when no secret exists.
var ErrNotFound = errors.New("secret not found")

// Scope names the owner of a group of secrets.
type Scope struct {
	prefix string
}

// ConnectionScope holds the credentials of a saved connection.
func ConnectionScope(connID string) Scope {
	// The bare id: entries written before scopes existed stay readable.
	return Scope{prefix: connID}
}

// KeyScope holds the material of a saved encryption key. A connection id
// never contains ":", so the two kinds of scope cannot collide.
func KeyScope(keyID string) Scope { return Scope{prefix: "key:" + keyID} }

func (s Scope) entry(name string) string { return s.prefix + "/" + name }

// Store keeps named secrets per scope. The keyring cannot list entries, so
// an owner removes its secrets by name.
type Store interface {
	Set(ctx context.Context, scope Scope, name string, value Secret) error
	Get(ctx context.Context, scope Scope, name string) (Secret, error)
	// Remove deletes one secret; a missing entry is fine.
	Remove(ctx context.Context, scope Scope, name string) error
}

var (
	_ Store = Keyring{}
	_ Store = (*Memory)(nil)
	_ Store = (*File)(nil)
)

// Keyring is the Secret Service–backed store. go-keyring takes no context:
// a canceled request is only refused before the D-Bus call.
type Keyring struct{}

func (Keyring) Set(ctx context.Context, scope Scope, name string, value Secret) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := keyring.Set(Service, scope.entry(name), value.Reveal()); err != nil {
		return fmt.Errorf("keyring: %w", err)
	}
	return nil
}

func (Keyring) Get(ctx context.Context, scope Scope, name string) (Secret, error) {
	if err := ctx.Err(); err != nil {
		return Secret{}, err
	}
	v, err := keyring.Get(Service, scope.entry(name))
	if errors.Is(err, keyring.ErrNotFound) {
		return Secret{}, ErrNotFound
	}
	if err != nil {
		return Secret{}, fmt.Errorf("keyring: %w", err)
	}
	return NewSecret(v), nil
}

func (Keyring) Remove(ctx context.Context, scope Scope, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := keyring.Delete(Service, scope.entry(name))
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("keyring: %w", err)
	}
	return nil
}

// Memory is an in-process store for tests (OCTOD_KEYRING=memory with -debug-api).
type Memory struct {
	mu sync.Mutex
	m  map[string]string
}

func NewMemory() *Memory { return &Memory{m: make(map[string]string)} }

func (s *Memory) Set(_ context.Context, scope Scope, name string, value Secret) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[scope.entry(name)] = value.Reveal()
	return nil
}

func (s *Memory) Get(_ context.Context, scope Scope, name string) (Secret, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[scope.entry(name)]
	if !ok {
		return Secret{}, ErrNotFound
	}
	return NewSecret(v), nil
}

func (s *Memory) Remove(_ context.Context, scope Scope, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, scope.entry(name))
	return nil
}

// Dump returns a copy of all entries (debug API only).
func (s *Memory) Dump() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.m)
}

// File is a JSON-file store for tests that restart the backend
// (OCTOD_KEYRING=file:<path>, debug API only). Never use it for real secrets.
type File struct {
	mem  *Memory
	path string
}

func NewFile(path string) (*File, error) {
	f := &File{mem: NewMemory(), path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read keyring file: %w", err)
	}
	if err := json.Unmarshal(data, &f.mem.m); err != nil {
		return nil, fmt.Errorf("decode keyring file: %w", err)
	}
	return f, nil
}

func (f *File) save() error {
	data, _ := json.Marshal(f.mem.Dump())
	return os.WriteFile(f.path, data, 0o600)
}

func (f *File) Set(ctx context.Context, scope Scope, name string, value Secret) error {
	_ = f.mem.Set(ctx, scope, name, value)
	return f.save()
}

func (f *File) Get(ctx context.Context, scope Scope, name string) (Secret, error) {
	return f.mem.Get(ctx, scope, name)
}

func (f *File) Remove(ctx context.Context, scope Scope, name string) error {
	_ = f.mem.Remove(ctx, scope, name)
	return f.save()
}
