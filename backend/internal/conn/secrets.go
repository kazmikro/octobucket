package conn

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Secrets reads the stored secrets of a connection. One the connection
// lists but the keyring lacks is an auth error.
func (m *Manager) Secrets(ctx context.Context, id string) (map[string]creds.Secret, error) {
	c, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	scope := creds.ConnectionScope(id)
	out := make(map[string]creds.Secret, len(c.Secrets))
	for _, name := range c.Secrets {
		s, err := m.secrets.Get(ctx, scope, name)
		if errors.Is(err, creds.ErrNotFound) {
			return nil, rpc.Errorf(rpc.KindAuth,
				"secret %s of %q is missing from the keyring", name, c.Name)
		}
		if err != nil {
			return nil, rpc.Errorf(rpc.KindInternal, "keyring unavailable: %v", err)
		}
		out[name] = s
	}
	return out, nil
}

func (m *Manager) MissingSecrets(ctx context.Context, id string) ([]string, error) {
	c, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, name := range c.Secrets {
		_, err := m.secrets.Get(ctx, creds.ConnectionScope(id), name)
		switch {
		case errors.Is(err, creds.ErrNotFound):
			missing = append(missing, name)
		case err != nil:
			return nil, err
		}
	}
	return missing, nil
}

// Saved returns a saved connection without its secrets: it reads no
// keyring.
func (m *Manager) Saved(id string) (source.Target, error) {
	c, err := m.Get(id)
	if err != nil {
		return source.Target{}, err
	}
	p, ok := m.providers.Provider(c.Provider)
	if !ok {
		return source.Target{}, rpc.Errorf(rpc.KindNotImplemented,
			"connection %q is to provider %q, which this version does not know", c.Name, c.Provider)
	}
	return source.Target{ConnID: id, Name: c.Name, Provider: p, Settings: c.Settings}, nil
}

// Target returns a saved connection together with its secrets.
func (m *Manager) Target(ctx context.Context, id string) (source.Target, error) {
	unlock := m.lockConn(id)
	defer unlock()
	t, err := m.Saved(id)
	if err != nil {
		return source.Target{}, err
	}
	if t.Secrets, err = m.Secrets(ctx, id); err != nil {
		return source.Target{}, err
	}
	return t, nil
}

// storeSecrets applies the secrets of a draft to the keyring (nil: keep,
// "": remove) and returns the names stored afterwards, in the kind's order.
func (m *Manager) storeSecrets(
	ctx context.Context, c Connection, stored []string, in map[string]*string,
) ([]string, error) {
	k, _ := m.providers.Kind(c.Kind)
	scope := creds.ConnectionScope(c.ID)
	// Not nil: the list goes to clients as an array.
	have := make([]string, 0, len(k.SecretNames()))
	for _, name := range k.SecretNames() {
		v, sent := in[name]
		switch {
		case !sent || v == nil:
			if slices.Contains(stored, name) {
				have = append(have, name)
			}
		case *v == "":
			if !slices.Contains(stored, name) {
				continue
			}
			if err := m.secrets.Remove(ctx, scope, name); err != nil {
				return nil, rpc.Errorf(rpc.KindInternal,
					"cannot remove %s from the keyring: %v", name, err)
			}
		default:
			if err := m.secrets.Set(ctx, scope, name, creds.NewSecret(*v)); err != nil {
				return nil, rpc.Errorf(rpc.KindInternal,
					"cannot store %s in the keyring: %v", name, err)
			}
			have = append(have, name)
		}
	}
	return have, nil
}

// forgetSecrets removes every secret the kind can have, listed or not.
func (m *Manager) forgetSecrets(ctx context.Context, c Connection) error {
	k, ok := m.providers.Kind(c.Kind)
	names := c.Secrets
	if ok {
		names = k.SecretNames()
	}
	scope := creds.ConnectionScope(c.ID)
	var errs []error
	for _, name := range names {
		errs = append(errs, m.secrets.Remove(ctx, scope, name))
	}
	return errors.Join(errs...)
}

// DraftSecrets are the secrets of a draft that has its values (a test of
// connection settings not saved yet), over the stored ones.
func DraftSecrets(stored map[string]creds.Secret, in map[string]*string) map[string]creds.Secret {
	out := maps.Clone(stored)
	if out == nil {
		out = make(map[string]creds.Secret, len(in))
	}
	for name, v := range in {
		switch {
		case v == nil:
		case *v == "":
			delete(out, name)
		default:
			out[name] = creds.NewSecret(*v)
		}
	}
	return out
}

// ReplaceSecrets writes secrets a runtime renewed, under the lock of the
// connection, while the stored values are still prev (source.SecretWriter).
// A name it adds joins the names of the connection. It calls no Forget.
func (m *Manager) ReplaceSecrets(ctx context.Context, id string, prev, next map[string]creds.Secret) error {
	unlock := m.lockConn(id)
	defer unlock()
	c, err := m.Get(id)
	if err != nil {
		return err
	}
	k, ok := m.providers.Kind(c.Kind)
	if !ok {
		return rpc.Errorf(rpc.KindNotImplemented, "connection %q is of kind %q, which this version does not know",
			c.Name, c.Kind)
	}
	names := k.SecretNames()
	for _, set := range []map[string]creds.Secret{prev, next} {
		for name := range set {
			if !slices.Contains(names, name) {
				return fmt.Errorf("unknown secret %q", name)
			}
		}
	}
	scope := creds.ConnectionScope(id)
	for _, name := range names {
		_, inPrev := prev[name]
		_, inNext := next[name]
		if !inPrev && !inNext {
			continue
		}
		if inNext && next[name].IsEmpty() {
			return fmt.Errorf("secret %q replaced with an empty value", name)
		}
		stored, err := m.storedSecret(ctx, scope, c, name)
		if err != nil {
			return err
		}
		if stored.Reveal() != prev[name].Reveal() {
			return source.ErrSecretsChanged
		}
	}
	added := false
	for _, name := range names {
		v, ok := next[name]
		if !ok {
			continue
		}
		if err := m.secrets.Set(ctx, scope, name, v); err != nil {
			return rpc.Errorf(rpc.KindInternal, "cannot store %s in the keyring: %v", name, err)
		}
		added = added || !slices.Contains(c.Secrets, name)
	}
	if !added {
		return nil
	}
	have := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := next[name]; ok || slices.Contains(c.Secrets, name) {
			have = append(have, name)
		}
	}
	c.Secrets = have
	found, err := m.replace(c)
	switch {
	case !found:
		return connNotFound(id)
	case err != nil:
		return rpc.Errorf(rpc.KindInternal, "cannot save connections: %v", err)
	}
	return nil
}

// storedSecret is the value of a secret in the keyring, empty for one the
// connection does not list or the keyring lacks.
func (m *Manager) storedSecret(ctx context.Context, scope creds.Scope, c Connection, name string) (creds.Secret, error) {
	if !slices.Contains(c.Secrets, name) {
		return creds.Secret{}, nil
	}
	s, err := m.secrets.Get(ctx, scope, name)
	switch {
	case errors.Is(err, creds.ErrNotFound):
		return creds.Secret{}, nil
	case err != nil:
		return creds.Secret{}, rpc.Errorf(rpc.KindInternal, "keyring unavailable: %v", err)
	}
	return s, nil
}
