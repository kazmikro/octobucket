// Package conn manages saved connections. Non-secret settings live in
// <config>/connections.json; secrets go to a creds.Store (keyring), under
// the names the connection's kind gives them.
package conn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"octobucket/backend/internal/config"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Connection is the persisted, non-secret part of a connection.
type Connection struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Provider string        `json:"provider"`
	Kind     source.KindID `json:"kind"`
	// Settings are the kind's, normalized by it.
	Settings json.RawMessage `json:"settings"`
	// Secrets names the secrets stored in the keyring, in the kind's order.
	Secrets []string `json:"secrets"`
}

// Input is what clients send to create, update or test a connection.
type Input = source.Draft

// fileVersion 2 keeps settings and secrets by kind. Files of version 1 (S3
// settings at the top level of a connection) are set aside, not converted.
const fileVersion = 2

type fileFormat struct {
	Version     int          `json:"version"`
	Connections []Connection `json:"connections"`
}

// Manager is the connection registry. Safe for concurrent use.
type Manager struct {
	providers *source.Registry
	// legacyPath is where Open moved a file of an earlier version.
	legacyPath string
	grants     Grants

	mu      sync.Mutex
	path    string
	secrets creds.Store
	conns   []Connection

	// A connection's lock orders the writes of its secrets (Update, Delete,
	// ReplaceSecrets), which last a keyring round trip each: m.mu, which
	// List takes, is not held that long.
	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

var (
	_ source.Connections  = (*Manager)(nil)
	_ source.SecretWriter = (*Manager)(nil)
)

type Option interface {
	apply(*options)
}

type options struct {
	log    *slog.Logger
	grants Grants
}

// Grants are the finished sign-ins drafts refer to (Draft.SignIn).
type Grants interface {
	// Grant is the result of sign-in id for the provider: false for one
	// that is unknown, unfinished or of another provider.
	Grant(id, provider string) (source.Grant, bool)
	// Consume forgets a grant a saved connection took.
	Consume(id string)
}

type grantsOption struct{ g Grants }

func (g grantsOption) apply(o *options) { o.grants = g.g }

// WithGrants lets drafts refer to the sign-ins of g (default: none, a draft
// with a sign-in is stale).
func WithGrants(g Grants) Option { return grantsOption{g: g} }

type loggerOption struct{ log *slog.Logger }

func (l loggerOption) apply(o *options) { o.log = l.log }

// WithLogger sets the logger for what Open does to a file of an earlier
// version (default: discard).
func WithLogger(l *slog.Logger) Option { return loggerOption{log: l} }

// Open loads <dir>/connections.json (missing file = no connections).
// Connections are to the providers of the registry. A file of an earlier
// version is renamed to connections.v1.json and its connections are not
// loaded: they are to be added again (LegacyIgnored).
func Open(dir string, secrets creds.Store, providers *source.Registry, opts ...Option) (*Manager, error) {
	var o options
	for _, opt := range opts {
		opt.apply(&o)
	}
	if o.log == nil {
		o.log = slog.New(slog.DiscardHandler)
	}
	m := &Manager{
		providers:  providers,
		path:       filepath.Join(dir, "connections.json"),
		legacyPath: filepath.Join(dir, "connections.v1.json"),
		secrets:    secrets,
		grants:     o.grants,
		locks:      make(map[string]*sync.Mutex),
	}
	data, err := os.ReadFile(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var f fileFormat
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", m.path, err)
	}
	if f.Version < fileVersion {
		to, err := setAside(m.path, m.legacyPath)
		if err != nil {
			return nil, fmt.Errorf("set aside %s: %w", m.path, err)
		}
		o.log.Warn("connections of an earlier version are not carried over; add them again",
			"file", to, "connections", len(f.Connections))
		return m, nil
	}
	if f.Version > fileVersion {
		return nil, fmt.Errorf("%s: version %d of a newer Octobucket", m.path, f.Version)
	}
	m.conns = f.Connections
	if m.upgradeSettings(o.log) {
		if err := m.saveLocked(); err != nil {
			// The upgraded settings work from memory; the file is upgraded
			// again on the next start or saved with the next change.
			o.log.Warn("cannot save the upgraded connections", "file", m.path, "err", err)
		}
	}
	return m, nil
}

// upgradeSettings brings settings saved in an earlier shape of their kind
// into the current one (source.SettingsUpgrader); true when it changed any.
func (m *Manager) upgradeSettings(log *slog.Logger) bool {
	var changed bool
	for i := range m.conns {
		c := &m.conns[i]
		p, k, ok := m.kindOf(*c)
		if !ok {
			continue
		}
		u, ok := k.(source.SettingsUpgrader)
		if !ok {
			continue
		}
		settings, upgraded, err := u.UpgradeSettings(p, c.Settings)
		if err != nil {
			log.Warn("cannot upgrade the settings of a connection", "id", c.ID, "err", err)
			continue
		}
		if upgraded {
			c.Settings = settings
			changed = true
		}
	}
	return changed
}

// setAside renames from to the first of to, to.2, to.3... that is free, so
// an earlier copy is not overwritten.
func setAside(from, to string) (string, error) {
	name := to
	for i := 2; ; i++ {
		if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			break
		}
		if i > 100 {
			return "", fmt.Errorf("%s: too many copies", to)
		}
		name = fmt.Sprintf("%s.%d", to, i)
	}
	return name, os.Rename(from, name)
}

// LegacyIgnored reports that connections of an earlier version were set
// aside and none were added since: clients say so where the list is empty.
func (m *Manager) LegacyIgnored() bool {
	m.mu.Lock()
	empty := len(m.conns) == 0
	m.mu.Unlock()
	if !empty {
		return false
	}
	_, err := os.Lstat(m.legacyPath)
	return err == nil
}

func (m *Manager) Summary(c Connection) string {
	p, k, ok := m.kindOf(c)
	if !ok {
		return ""
	}
	return k.Summary(p, c.Settings)
}

// StorageKey identifies what a connection addresses, so two connections to
// the same storage compare equal (sync jobs must not overlap even across
// connections).
func (m *Manager) StorageKey(c Connection) string {
	p, k, ok := m.kindOf(c)
	if !ok {
		return "connection:" + c.ID
	}
	return string(c.Kind) + ":" + k.StorageKey(p, c.Settings)
}

// StorageRoot is where the paths of a connection start in the storage of
// its StorageKey.
func (m *Manager) StorageRoot(c Connection) string {
	p, k, ok := m.kindOf(c)
	if !ok {
		return ""
	}
	return k.StorageRoot(p, c.Settings)
}

// LoginRoot names the login folder a connection starts in, "" when its kind
// knows where it starts (see source.LoginRootKind).
func (m *Manager) LoginRoot(c Connection) string {
	p, k, ok := m.kindOf(c)
	if !ok {
		return ""
	}
	lk, ok := k.(source.LoginRootKind)
	if !ok {
		return ""
	}
	return lk.LoginRoot(p, c.Settings)
}

// NormalizePrefix makes a prefix that is an address already the one the
// kind of the connection addresses (source.Kind.NormalizePrefix).
func (m *Manager) NormalizePrefix(c Connection, prefix string) (string, error) {
	_, k, ok := m.kindOf(c)
	if !ok {
		return "", rpc.Errorf(rpc.KindNotImplemented, "unknown provider %q", c.Provider)
	}
	return k.NormalizePrefix(prefix)
}

// NormalizeTypedPrefix is NormalizePrefix of a prefix a person typed
// (source.TypedPrefixKind).
func (m *Manager) NormalizeTypedPrefix(c Connection, text string) (string, error) {
	_, k, ok := m.kindOf(c)
	if !ok {
		return "", rpc.Errorf(rpc.KindNotImplemented, "unknown provider %q", c.Provider)
	}
	if tk, ok := k.(source.TypedPrefixKind); ok {
		text = tk.TypedPrefix(text)
	}
	return k.NormalizePrefix(text)
}

func (m *Manager) kindOf(c Connection) (source.Provider, source.Kind, bool) {
	p, ok := m.providers.Provider(c.Provider)
	if !ok {
		return nil, nil, false
	}
	k, ok := m.providers.Kind(p.Kind())
	return p, k, ok
}

// Available reports whether the documented matrix of a connection's provider
// offers a feature (anything but unsupported).
func (m *Manager) Available(connID string, id source.FeatureID) (bool, error) {
	c, err := m.Get(connID)
	if err != nil {
		return false, err
	}
	matrix, ok := m.providers.Matrix(c.Provider)
	if !ok {
		return false, nil
	}
	i := slices.IndexFunc(matrix, func(f source.Feature) bool { return f.ID == id })
	return i >= 0 && matrix[i].Status != source.StatusUnsupported, nil
}

func (m *Manager) List() []Connection {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.conns)
}

func (m *Manager) Get(id string) (Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := m.indexLocked(id)
	if idx < 0 {
		return Connection{}, connNotFound(id)
	}
	return m.conns[idx], nil
}

func (m *Manager) Create(ctx context.Context, in Input) (Connection, error) {
	if err := m.Normalize(&in, source.SecretRequired); err != nil {
		return Connection{}, first(err)
	}
	if err := m.checkAcknowledged(in); err != nil {
		return Connection{}, err
	}
	p, _ := m.providers.Provider(in.Provider)
	c := Connection{
		ID: newID(), Name: in.Name, Provider: in.Provider, Kind: p.Kind(), Settings: in.Settings,
	}
	have, err := m.storeSecrets(ctx, c, nil, in.Secrets)
	if err != nil {
		_ = m.forgetSecrets(ctx, c)
		return Connection{}, err
	}
	c.Secrets = have
	if err := m.add(c); err != nil {
		_ = m.forgetSecrets(ctx, c)
		return Connection{}, rpc.Errorf(rpc.KindInternal, "cannot save connections: %v", err)
	}
	m.consume(in.SignIn)
	return c, nil
}

func (m *Manager) Update(ctx context.Context, id string, in Input) (Connection, error) {
	if err := m.Normalize(&in, source.SecretOptional); err != nil {
		return Connection{}, first(err)
	}
	if err := m.checkAcknowledged(in); err != nil {
		return Connection{}, err
	}
	c, touched, err := m.update(ctx, id, in)
	if touched {
		// Also after a failed save: the keyring may already hold new secrets.
		m.changed(id)
	}
	if err == nil {
		m.consume(in.SignIn)
	}
	return c, err
}

// consume forgets the sign-in a saved connection took.
func (m *Manager) consume(signIn string) {
	if signIn != "" && m.grants != nil {
		m.grants.Consume(signIn)
	}
}

// update applies a normalized draft under the lock of the connection;
// touched is whether it got as far as the keyring.
func (m *Manager) update(ctx context.Context, id string, in Input) (_ Connection, touched bool, _ error) {
	unlock := m.lockConn(id)
	defer unlock()
	c, err := m.Get(id)
	if err != nil {
		return Connection{}, false, err
	}
	p, _ := m.providers.Provider(in.Provider)
	if p.Kind() != c.Kind {
		return Connection{}, false, rpc.InvalidParamsf(
			"a connection of kind %s cannot become one of kind %s", c.Kind, p.Kind())
	}
	c.Name, c.Provider, c.Settings = in.Name, in.Provider, in.Settings
	have, err := m.storeSecrets(ctx, c, c.Secrets, in.Secrets)
	if err != nil {
		return Connection{}, true, err
	}
	c.Secrets = have
	found, err := m.replace(c)
	if !found {
		return Connection{}, false, connNotFound(id)
	}
	if err != nil {
		return Connection{}, true, rpc.Errorf(rpc.KindInternal, "cannot save connections: %v", err)
	}
	return c, true, nil
}

func (m *Manager) Delete(ctx context.Context, id string) error {
	unlock := m.lockConn(id)
	defer unlock()
	c, err := m.Get(id)
	if err != nil {
		return err
	}
	found, err := m.remove(id)
	if !found {
		return connNotFound(id)
	}
	if err != nil {
		return rpc.Errorf(rpc.KindInternal, "cannot save connections: %v", err)
	}
	m.changed(id)
	if err := m.forgetSecrets(ctx, c); err != nil {
		return rpc.Errorf(rpc.KindInternal,
			"connection removed, but keyring cleanup failed: %v", err).WithDetail(DetailSecretsLeft)
	}
	return nil
}

// lockConn takes the lock of a connection and returns its release.
func (m *Manager) lockConn(id string) func() {
	m.locksMu.Lock()
	l, ok := m.locks[id]
	if !ok {
		l = &sync.Mutex{}
		m.locks[id] = l
	}
	m.locksMu.Unlock()
	l.Lock()
	return l.Unlock
}

// changed tells the runtimes that keep something of the connection
// (Registry.Forget) that it changed or is gone; called outside the lock.
func (m *Manager) changed(id string) {
	m.providers.Forget(id)
}

// add appends c and saves; on a failed save the list is left as it was.
func (m *Manager) add(c Connection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.conns = append(m.conns, c)
	if err := m.saveLocked(); err != nil {
		m.conns = slices.DeleteFunc(m.conns, func(x Connection) bool { return x.ID == c.ID })
		return err
	}
	return nil
}

// replace swaps in c (matched by ID) and saves; on a failed save the list is
// left as it was. found is false when the connection is gone.
func (m *Manager) replace(c Connection) (found bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := m.indexLocked(c.ID)
	if idx < 0 {
		return false, nil
	}
	prev := m.conns[idx]
	m.conns[idx] = c
	err = m.saveLocked()
	if err != nil {
		m.conns[idx] = prev
	}
	return true, err
}

// remove deletes the connection and saves; on a failed save the list is left
// as it was. found is false when there is no such connection.
func (m *Manager) remove(id string) (found bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := m.indexLocked(id)
	if idx < 0 {
		return false, nil
	}
	removed := m.conns[idx]
	m.conns = slices.Delete(m.conns, idx, idx+1)
	err = m.saveLocked()
	if err != nil {
		m.conns = slices.Insert(m.conns, idx, removed)
	}
	return true, err
}

func (m *Manager) indexLocked(id string) int {
	return slices.IndexFunc(m.conns, func(c Connection) bool { return c.ID == id })
}

func (m *Manager) saveLocked() error {
	f := fileFormat{Version: fileVersion, Connections: m.conns}
	if f.Connections == nil {
		f.Connections = []Connection{}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(m.path, append(data, '\n'))
}

func connNotFound(id string) error {
	return rpc.Errorf(rpc.KindNotFound, "connection %s not found", id)
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
