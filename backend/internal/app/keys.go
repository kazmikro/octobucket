package app

import (
	"context"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

type keyImportParams struct {
	Name string `json:"name"`
	// Key is the 256-bit key as base64 or hex. It is the only time key
	// material crosses the IPC; later requests name the key by id.
	Key string `json:"key"`
}

type keyCheckParams struct {
	// Name is judged when given: the dialog of an import sends it, a check
	// of the key alone does not.
	Name *string `json:"name,omitempty"`
	// Key is the text examined. It is neither kept nor logged; a whole key
	// is taught to the redactor as key.import does.
	Key string `json:"key"`
}

type keyDeleteParams struct {
	ID string `json:"id"`
	// ConfirmObjects and ConfirmPlaces are the numbers of known objects and
	// of places under the key the user accepts to lose; they must equal the
	// knownObjects and the length of places of key.list.
	ConfirmObjects int `json:"confirmObjects,omitempty"`
	ConfirmPlaces  int `json:"confirmPlaces,omitempty"`
}

func (p keyDeleteParams) Validate() error { return required("id", p.ID) }

type keyRenameParams struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (p keyRenameParams) Validate() error { return required("id", p.ID) }

type keyDefaultParams struct {
	ConnID string `json:"connectionId"`
	Bucket string `json:"bucket,omitempty"`
	KeyID  string `json:"keyId,omitempty"`
}

func (p keyDefaultParams) Validate() error { return required("connectionId", p.ConnID) }

type keyScopeParams struct {
	ConnID string `json:"connectionId"`
	Bucket string `json:"bucket,omitempty"`
}

func (p keyScopeParams) Validate() error { return required("connectionId", p.ConnID) }

// keyUse is one place where a key is a default.
type keyUse struct {
	ConnID string `json:"connectionId"`
	Bucket string `json:"bucket,omitempty"`
}

// keyPlace is a bucket where known objects are encrypted with a key.
type keyPlace struct {
	ConnID  string `json:"connectionId"`
	Bucket  string `json:"bucket"`
	Objects int    `json:"objects"`
	// Removed: the connection was deleted; Objects is the number known
	// then, and the connection is named by what it was.
	Removed        bool   `json:"removed,omitempty"`
	ConnectionName string `json:"connectionName,omitempty"`
	Where          string `json:"where,omitempty"`
}

type keyView struct {
	keys.Key

	Uses         []keyUse   `json:"uses"`
	KnownObjects int        `json:"knownObjects"`
	Places       []keyPlace `json:"places"`
}

// keyPlaces returns, per key, where known objects need it and how many.
func (a *App) keyPlaces(ctx context.Context) (map[string][]keyPlace, map[string]int, error) {
	found, err := a.catalog.KeyPlaces(ctx)
	if err != nil {
		return nil, nil, rpc.Errorf(rpc.KindInternal, "cannot read the catalog: %v", err)
	}
	places := make(map[string][]keyPlace, len(found))
	objects := make(map[string]int, len(found))
	for keyID, list := range found {
		for _, p := range list {
			places[keyID] = append(places[keyID], keyPlace{
				ConnID: p.Conn, Bucket: p.Bucket, Objects: p.Objects,
				Removed: p.Removed, ConnectionName: p.ConnName, Where: p.Where,
			})
			objects[keyID] += p.Objects
		}
	}
	return places, objects, nil
}

var (
	_ rpc.Validator = (*keyDefaultParams)(nil)
	_ rpc.Validator = (*keyDeleteParams)(nil)
	_ rpc.Validator = (*keyRenameParams)(nil)
	_ rpc.Validator = (*keyScopeParams)(nil)
)

func (a *App) registerKeys() {
	s := a.srv

	s.Handle("key.list", rpc.Typed(a.listKeys))
	s.Handle("key.check", rpc.Typed(a.checkKey))
	s.Handle("key.import", rpc.Typed(a.importKey))
	s.Handle("key.rename", rpc.Typed(a.renameKey))
	s.Handle("key.delete", rpc.Typed(a.deleteKey))

	s.Handle("key.defaults", rpc.Typed(a.keyDefaults))
	s.Handle("key.setDefault", rpc.Typed(a.setKeyDefault))
	s.Handle("key.clearDefault", rpc.Typed(a.clearKeyDefault))
}

func (a *App) listKeys(ctx context.Context, _ rpc.Empty) (items[keyView], error) {
	places, objects, err := a.keyPlaces(ctx)
	if err != nil {
		return items[keyView]{}, err
	}
	uses := make(map[string][]keyUse)
	for _, c := range a.conns.List() {
		for _, d := range a.keys.Defaults(c.ID) {
			if d.KeyID != "" {
				uses[d.KeyID] = append(uses[d.KeyID], keyUse{ConnID: d.ConnID, Bucket: d.Bucket})
			}
		}
	}
	list := a.keys.List()
	out := make([]keyView, 0, len(list))
	for _, k := range list {
		u := uses[k.ID]
		if u == nil {
			u = []keyUse{}
		}
		p := places[k.ID]
		if p == nil {
			p = []keyPlace{}
		}
		out = append(out, keyView{Key: k, Uses: u, KnownObjects: objects[k.ID], Places: p})
	}
	return newItems(out), nil
}

func (a *App) importKey(ctx context.Context, p keyImportParams) (keys.Key, error) {
	material := creds.NewSecret(p.Key)
	a.redactor.Add(material) // as typed; the stored form is learned by the store
	return a.keys.Import(ctx, p.Name, material)
}

func (a *App) checkKey(ctx context.Context, p keyCheckParams) (keys.Inspection, error) {
	material := creds.NewSecret(p.Key)
	in := a.keys.Check(ctx, p.Name, material)
	if in.Fingerprint != "" {
		a.redactor.Add(material)
	}
	return in, nil
}

func (a *App) renameKey(_ context.Context, p keyRenameParams) (keys.Key, error) {
	return a.keys.Rename(p.ID, p.Name)
}

// deleteKey refuses to drop a key known objects need, or that encrypted
// objects of a bucket once, unless the user confirmed the current numbers:
// the material is gone afterwards, and the application keeps no other copy
// of it.
func (a *App) deleteKey(ctx context.Context, p keyDeleteParams) (rpc.Empty, error) {
	if err := a.jobs.CheckKeyUnused(p.ID); err != nil {
		return rpc.Empty{}, err
	}
	// Checked again as the key is removed; refused before the count, which
	// a running operation still changes.
	if err := a.keys.CheckUnheld(p.ID); err != nil {
		return rpc.Empty{}, err
	}
	places, objects, err := a.keyPlaces(ctx)
	if err != nil {
		return rpc.Empty{}, err
	}
	n, at := objects[p.ID], len(places[p.ID])
	if (n > 0 || at > 0) && (p.ConfirmObjects != n || p.ConfirmPlaces != at) {
		return rpc.Empty{}, rpc.Errorf(rpc.KindConflict,
			"%d known objects in %d buckets are encrypted with the key and would become "+
				"unreadable; confirm their numbers", n, at).
			WithDetail(keys.ProblemKnownObjects).WithParams(map[string]any{"objects": n, "places": at})
	}
	if err := a.forgetRemovedDefaults(); err != nil {
		return rpc.Empty{}, err
	}
	// The catalog forgets the key while its material is still there: should
	// that fail, the key stays, and no record names a key that is gone.
	forget := func(ctx context.Context) error {
		return a.catalog.ForgetKey(ctx, p.ID, source.EncryptionNoKey)
	}
	return rpc.Empty{}, a.keys.Delete(ctx, p.ID, forget)
}

func (a *App) keyDefaults(_ context.Context, p connParams) (items[keys.Default], error) {
	if _, err := a.conns.Get(p.ConnID); err != nil {
		return items[keys.Default]{}, err
	}
	return newItems(a.keys.Defaults(p.ConnID)), nil
}

func (a *App) setKeyDefault(_ context.Context, p keyDefaultParams) (rpc.Empty, error) {
	if _, err := a.conns.Get(p.ConnID); err != nil {
		return rpc.Empty{}, err
	}
	return rpc.Empty{}, a.keys.SetDefault(keys.Default{
		ConnID: p.ConnID, Bucket: p.Bucket, KeyID: p.KeyID,
	})
}

func (a *App) clearKeyDefault(_ context.Context, p keyScopeParams) (rpc.Empty, error) {
	return rpc.Empty{}, a.keys.ClearDefault(p.ConnID, p.Bucket)
}
