// Package keys is the vault of SSE-C keys. Names, ids and the defaults of
// connections and buckets live in <config>/keys.json; the key material goes
// to a creds.Store (keyring) and never to that file.
package keys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"octobucket/backend/internal/config"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Key is the non-secret description of a saved key.
type Key struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Fingerprint identifies the material without revealing it: importing
	// the same key twice is noticed, and two installations can be compared.
	Fingerprint string    `json:"fingerprint"`
	Created     time.Time `json:"created"`
}

// Default is the key of a connection, or of one bucket of it (Bucket != ""):
// new objects are encrypted with it, and it is tried on objects that do not
// open without a key. An empty key id means no customer key. A bucket
// default replaces the connection default.
type Default struct {
	ConnID string `json:"connectionId"`
	Bucket string `json:"bucket,omitempty"`
	KeyID  string `json:"keyId,omitempty"`
}

type fileFormat struct {
	Version  int       `json:"version"`
	Keys     []Key     `json:"keys"`
	Defaults []Default `json:"defaults"`
}

// defaultV1 is a default of version 1, with separate read and write keys.
type defaultV1 struct {
	ConnID     string `json:"connectionId"`
	Bucket     string `json:"bucket,omitempty"`
	ReadKeyID  string `json:"readKeyId,omitempty"`
	WriteKeyID string `json:"writeKeyId,omitempty"`
}

const fileVersion = 2

// Vault is the key registry. Safe for concurrent use.
type Vault struct {
	path    string
	secrets creds.Store
	now     func() time.Time

	mu        sync.Mutex
	keys      []Key
	defaults  []Default
	plainJobs map[bucketID]int
	holds     map[string]int
}

type bucketID struct{ conn, bucket string }

// materialName is the name of a key's material in its creds scope.
const materialName = "material"

// Open loads <dir>/keys.json (missing file = no keys).
func Open(dir string, secrets creds.Store) (*Vault, error) {
	v := &Vault{path: filepath.Join(dir, "keys.json"), secrets: secrets, now: time.Now}
	data, err := os.ReadFile(v.path)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	var f fileFormat
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", v.path, err)
	}
	if f.Version > fileVersion {
		return nil, fmt.Errorf("%s: version %d of a newer Octobucket", v.path, f.Version)
	}
	if f.Version < fileVersion {
		if f.Defaults, err = defaultsV1(data); err != nil {
			return nil, fmt.Errorf("%s: %w", v.path, err)
		}
	}
	v.keys, v.defaults = f.Keys, f.Defaults
	return v, nil
}

// defaultsV1 reads the defaults of a version 1 file. The read key wins over
// a different write key: objects already in the bucket stay readable.
func defaultsV1(data []byte) ([]Default, error) {
	var f struct {
		Defaults []defaultV1 `json:"defaults"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	out := make([]Default, 0, len(f.Defaults))
	for _, d := range f.Defaults {
		keyID := d.ReadKeyID
		if keyID == "" {
			keyID = d.WriteKeyID
		}
		out = append(out, Default{ConnID: d.ConnID, Bucket: d.Bucket, KeyID: keyID})
	}
	return out, nil
}

func (v *Vault) List() []Key {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.keys)
}

// Problems of key.check and key.import: the code of a problem of the name or
// of the key text (field "name" or "key").
const (
	ProblemNameRequired     = "keyNameRequired"
	ProblemNameTaken        = "keyNameTaken"
	ProblemMaterialRequired = "keyMaterialRequired"
	ProblemMaterialEncoding = "keyMaterialEncoding"
	// ProblemMaterialLength has params {format, bits, wantBits}.
	ProblemMaterialLength = "keyMaterialLength"
	// ProblemDuplicate is material saved already, params {name,
	// fingerprint} of that key; key.import refuses it as a conflict.
	ProblemDuplicate = "keyDuplicate"
)

// ProblemKnownObjects refuses key.delete of a key known objects are
// encrypted with, params {objects}: their number, which the request must
// confirm.
const ProblemKnownObjects = "keyKnownObjects"

// ProblemKeyInUse refuses key.delete of a key a running operation holds
// (Hold): what it writes would be encrypted with a key that no longer exists.
const ProblemKeyInUse = "keyInUse"

func Problems() []string {
	return []string{
		ProblemNameRequired, ProblemNameTaken, ProblemMaterialRequired, ProblemMaterialEncoding,
		ProblemMaterialLength, ProblemDuplicate, ProblemKnownObjects, ProblemKeyInUse,
	}
}

// Problem is one thing wrong with the name or the key text.
type Problem struct {
	Field  string         `json:"field"`
	Reason string         `json:"reason"`
	Params map[string]any `json:"params,omitempty"`
}

// Inspection is what Check finds in a key text: the encoding recognized
// ("hex", "base64", "" for neither), the bits it holds, the fingerprint of a
// whole key, and every problem (none: Import would take it).
type Inspection struct {
	Format      string    `json:"format"`
	Bits        int       `json:"bits"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Problems    []Problem `json:"problems"`
}

// Check judges a name and a key text as Import does, without saving
// anything. A nil name is not judged (the key alone is examined).
func (v *Vault) Check(ctx context.Context, name *string, material creds.Secret) Inspection {
	v.mu.Lock()
	defer v.mu.Unlock()
	in, _, _ := v.inspectLocked(ctx, name, material)
	return in
}

// Import saves a 256-bit key given as base64 or hex text. Reimporting the
// material of a damaged or missing keyring entry keeps its ID and bindings.
func (v *Vault) Import(ctx context.Context, name string, material creds.Secret) (Key, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	name = strings.TrimSpace(name)
	in, raw, recoverKey := v.inspectLocked(ctx, &name, material)
	if len(in.Problems) > 0 {
		return Key{}, problemError(in.Problems[0])
	}
	k := recoverKey
	if k.ID == "" {
		k = Key{ID: newID(), Name: name, Fingerprint: in.Fingerprint, Created: v.now().UTC()}
	}
	scope := creds.KeyScope(k.ID)
	stored := creds.NewSecret(base64.StdEncoding.EncodeToString(raw))
	if err := v.secrets.Set(ctx, scope, materialName, stored); err != nil {
		return Key{}, rpc.Errorf(rpc.KindInternal, "cannot store the key in the keyring: %v", err)
	}
	if recoverKey.ID != "" {
		return k, nil
	}
	v.keys = append(v.keys, k)
	if err := v.saveLocked(); err != nil {
		v.keys = v.keys[:len(v.keys)-1]
		_ = v.secrets.Remove(ctx, scope, materialName)
		return Key{}, rpc.Errorf(rpc.KindInternal, "cannot save keys: %v", err)
	}
	return k, nil
}

func fingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func (v *Vault) inspectLocked(ctx context.Context, name *string, material creds.Secret) (Inspection, []byte, Key) {
	in := Inspection{Problems: []Problem{}}
	raw, format, p, bad := decode(material.Reveal())
	in.Format, in.Bits = format, len(raw)*8
	var duplicate, recoverKey Key
	if !bad {
		in.Fingerprint = fingerprint(raw)
		for _, k := range v.keys {
			if k.Fingerprint == in.Fingerprint {
				duplicate = k
				break
			}
		}
		if duplicate.ID != "" && (name == nil || strings.TrimSpace(*name) == duplicate.Name) {
			s, err := v.secrets.Get(ctx, creds.KeyScope(duplicate.ID), materialName)
			if errors.Is(err, creds.ErrNotFound) || err == nil && !materialMatches(duplicate, s) {
				recoverKey, duplicate = duplicate, Key{}
			}
		}
	}
	if name != nil {
		n := strings.TrimSpace(*name)
		switch {
		case n == "":
			in.Problems = append(in.Problems, Problem{Field: "name", Reason: ProblemNameRequired})
		case slices.ContainsFunc(v.keys, func(k Key) bool { return k.Name == n && k.ID != recoverKey.ID }):
			in.Problems = append(in.Problems, nameTaken(n))
		}
	}
	if bad {
		in.Problems = append(in.Problems, p)
	}
	if duplicate.ID != "" {
		in.Problems = append(in.Problems, Problem{
			Field: "key", Reason: ProblemDuplicate,
			Params: map[string]any{"name": duplicate.Name, "fingerprint": duplicate.Fingerprint},
		})
	}
	return in, raw, recoverKey
}

func materialMatches(k Key, stored creds.Secret) bool {
	_, err := decodeStored(k, stored)
	return err == nil
}

func decodeStored(k Key, stored creds.Secret) (source.CustomerKey, error) {
	raw, err := base64.StdEncoding.DecodeString(stored.Reveal())
	if err == nil && fingerprint(raw) == k.Fingerprint {
		if key, err := source.NewCustomerKey(raw); err == nil {
			return key, nil
		}
	}
	return source.CustomerKey{}, rpc.Errorf(rpc.KindInternal,
		"the keyring entry of the key %q is damaged; import it again using the same name", k.Name)
}

func nameTaken(name string) Problem {
	return Problem{Field: "name", Reason: ProblemNameTaken, Params: map[string]any{"name": name}}
}

func problemError(p Problem) error {
	if p.Reason == ProblemDuplicate {
		e := rpc.Errorf(rpc.KindConflict, "this key is already saved as %q", p.Params["name"])
		e.Data.Detail, e.Data.Field = p.Reason, p.Field
		return e.WithParams(p.Params)
	}
	e := rpc.Problemf(p.Field, p.Reason, "%s", problemMessages[p.Reason])
	if p.Params != nil {
		e = e.WithParams(p.Params)
	}
	return e
}

var problemMessages = map[string]string{
	ProblemNameRequired:     "name is required",
	ProblemNameTaken:        "a key with this name already exists",
	ProblemMaterialRequired: "the key is required",
	ProblemMaterialEncoding: "the key is neither base64 nor hex",
	ProblemMaterialLength:   "the key must be 256 bits",
}

func (v *Vault) Rename(id, name string) (Key, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Key{}, problemError(Problem{Field: "name", Reason: ProblemNameRequired})
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	idx := v.indexLocked(id)
	if idx < 0 {
		return Key{}, keyNotFound(id)
	}
	for i, other := range v.keys {
		if i != idx && other.Name == name {
			return Key{}, problemError(nameTaken(name))
		}
	}
	prev := v.keys[idx].Name
	v.keys[idx].Name = name
	if err := v.saveLocked(); err != nil {
		v.keys[idx].Name = prev
		return Key{}, rpc.Errorf(rpc.KindInternal, "cannot save keys: %v", err)
	}
	return v.keys[idx], nil
}

// Delete forgets a key. Objects written with it become unreadable unless the
// key exists elsewhere, so a key that is still a default or held is refused.
// forget (nil: nothing), for what names the key elsewhere, runs once the key
// is out of keys.json and while its material is still in the keyring: when
// it fails, the key is put back as it was. The material goes last; when
// that fails, the key is deleted all the same and the error says so.
func (v *Vault) Delete(ctx context.Context, id string, forget func(ctx context.Context) error) error {
	removed, idx, err := v.remove(id)
	if err != nil {
		return err
	}
	if forget != nil {
		if err := forget(ctx); err != nil {
			if restoreErr := v.restore(idx, removed); restoreErr != nil {
				return rpc.Errorf(rpc.KindInternal,
					"the key is removed from the list, but what names it could not be updated (%v) "+
						"and the key could not be put back (%v); its material is still in the keyring",
					err, restoreErr)
			}
			return rpc.Errorf(rpc.KindInternal, "the key was not deleted: %v", err)
		}
	}
	if err := v.secrets.Remove(ctx, creds.KeyScope(id), materialName); err != nil {
		return rpc.Errorf(rpc.KindInternal,
			"the key is deleted, but its material could not be removed from the keyring: %v", err)
	}
	return nil
}

func (v *Vault) restore(idx int, k Key) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	idx = min(idx, len(v.keys))
	v.keys = slices.Insert(v.keys, idx, k)
	if err := v.saveLocked(); err != nil {
		v.keys = slices.Delete(v.keys, idx, idx+1)
		return err
	}
	return nil
}

func (v *Vault) remove(id string) (Key, int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	idx := v.indexLocked(id)
	if idx < 0 {
		return Key{}, 0, keyNotFound(id)
	}
	for _, d := range v.defaults {
		if d.KeyID == id {
			return Key{}, 0, rpc.Errorf(rpc.KindConflict,
				"the key is a default of a connection or bucket; change that first")
		}
	}
	if err := v.checkUnheldLocked(id); err != nil {
		return Key{}, 0, err
	}
	removed := v.keys[idx]
	v.keys = slices.Delete(v.keys, idx, idx+1)
	if err := v.saveLocked(); err != nil {
		v.keys = slices.Insert(v.keys, idx, removed)
		return Key{}, 0, rpc.Errorf(rpc.KindInternal, "cannot save keys: %v", err)
	}
	return removed, idx, nil
}

// Hold keeps a key from being deleted while an operation uses its material,
// from before its first write until the last one is recorded. release is
// safe to call more than once.
func (v *Vault) Hold(id string) (release func(), err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.indexLocked(id) < 0 {
		return nil, keyNotFound(id)
	}
	if v.holds == nil {
		v.holds = make(map[string]int)
	}
	v.holds[id]++
	return sync.OnceFunc(func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.holds[id]--; v.holds[id] == 0 {
			delete(v.holds, id)
		}
	}), nil
}

// HoldMaterial is Hold and Material together; release is nil on an error.
func (v *Vault) HoldMaterial(ctx context.Context, id string) (source.CustomerKey, func(), error) {
	release, err := v.Hold(id)
	if err != nil {
		return source.CustomerKey{}, nil, err
	}
	k, err := v.Material(ctx, id)
	if err != nil {
		release()
		return source.CustomerKey{}, nil, err
	}
	return k, release, nil
}

// CheckUnheld refuses a key a running operation holds (ProblemKeyInUse).
func (v *Vault) CheckUnheld(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.checkUnheldLocked(id)
}

func (v *Vault) checkUnheldLocked(id string) error {
	if v.holds[id] == 0 {
		return nil
	}
	return rpc.Errorf(rpc.KindConflict,
		"a running transfer, copy or other operation uses the key; wait for it or stop it").
		WithDetail(ProblemKeyInUse)
}

// Material returns the key itself.
func (v *Vault) Material(ctx context.Context, id string) (source.CustomerKey, error) {
	v.mu.Lock()
	idx := v.indexLocked(id)
	var meta Key
	if idx >= 0 {
		meta = v.keys[idx]
	}
	v.mu.Unlock()
	if idx < 0 {
		return source.CustomerKey{}, keyNotFound(id)
	}
	stored, err := v.secrets.Get(ctx, creds.KeyScope(id), materialName)
	if errors.Is(err, creds.ErrNotFound) {
		return source.CustomerKey{}, rpc.Errorf(rpc.KindKeyRequired,
			"the key %q is missing from the keyring; import it again using the same name", meta.Name)
	}
	if err != nil {
		return source.CustomerKey{}, rpc.Errorf(rpc.KindInternal, "keyring unavailable: %v", err)
	}
	return decodeStored(meta, stored)
}

// Defaults lists the defaults of a connection: its own and its buckets'.
func (v *Vault) Defaults(connID string) []Default {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []Default
	for _, d := range v.defaults {
		if d.ConnID == connID {
			out = append(out, d)
		}
	}
	return out
}

// SetDefault stores d, replacing the default of the same connection and bucket.
func (v *Vault) SetDefault(d Default) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if d.KeyID != "" && v.indexLocked(d.KeyID) < 0 {
		return keyNotFound(d.KeyID)
	}
	prev := slices.Clone(v.defaults)
	idx := v.defaultIndexLocked(d.ConnID, d.Bucket)
	if idx < 0 {
		v.defaults = append(v.defaults, d)
	} else {
		v.defaults[idx] = d
	}
	return v.saveDefaultsLocked(prev)
}

// ClearDefault removes a default: a bucket then follows its connection, a
// connection uses no key.
func (v *Vault) ClearDefault(connID, bucket string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	idx := v.defaultIndexLocked(connID, bucket)
	if idx < 0 {
		return nil
	}
	prev := slices.Clone(v.defaults)
	v.defaults = slices.Delete(v.defaults, idx, idx+1)
	return v.saveDefaultsLocked(prev)
}

// ForgetConnection removes every default of a deleted connection.
func (v *Vault) ForgetConnection(connID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	prev := slices.Clone(v.defaults)
	v.defaults = slices.DeleteFunc(v.defaults, func(d Default) bool { return d.ConnID == connID })
	if len(v.defaults) == len(prev) {
		return nil
	}
	return v.saveDefaultsLocked(prev)
}

// ForgetConnectionsExcept removes the defaults of every connection exists
// does not know.
func (v *Vault) ForgetConnectionsExcept(exists func(connID string) bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	prev := slices.Clone(v.defaults)
	v.defaults = slices.DeleteFunc(v.defaults, func(d Default) bool { return !exists(d.ConnID) })
	if len(v.defaults) == len(prev) {
		return nil
	}
	return v.saveDefaultsLocked(prev)
}

func (v *Vault) Has(id string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.indexLocked(id) >= 0
}

// DefaultFor returns the default in effect for a bucket: its own, else the
// connection's, else none.
func (v *Vault) DefaultFor(connID, bucket string) Default {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.defaultForLocked(connID, bucket)
}

func (v *Vault) defaultForLocked(connID, bucket string) Default {
	if idx := v.defaultIndexLocked(connID, bucket); idx >= 0 {
		return v.defaults[idx]
	}
	if idx := v.defaultIndexLocked(connID, ""); idx >= 0 {
		return v.defaults[idx]
	}
	return Default{ConnID: connID}
}

// ReservePlainJob keeps the checked policy in force while an external process
// writes the destination. The process cannot adopt a new key partway through.
func (v *Vault) ReservePlainJob(connID, bucket string) (release func(), allowed bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.defaultForLocked(connID, bucket).KeyID != "" {
		return nil, false
	}
	if v.plainJobs == nil {
		v.plainJobs = make(map[bucketID]int)
	}
	b := bucketID{connID, bucket}
	v.plainJobs[b]++
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.plainJobs[b]--; v.plainJobs[b] == 0 {
			delete(v.plainJobs, b)
		}
	}, true
}

func (v *Vault) saveDefaultsLocked(prev []Default) error {
	for b := range v.plainJobs {
		if v.defaultForLocked(b.conn, b.bucket).KeyID != "" {
			v.defaults = prev
			return rpc.Errorf(rpc.KindConflict,
				"a running job writes bucket %q without a customer key; stop it before changing its encryption default", b.bucket)
		}
	}
	if err := v.saveLocked(); err != nil {
		v.defaults = prev
		return rpc.Errorf(rpc.KindInternal, "cannot save keys: %v", err)
	}
	return nil
}

func (v *Vault) indexLocked(id string) int {
	return slices.IndexFunc(v.keys, func(k Key) bool { return k.ID == id })
}

func (v *Vault) defaultIndexLocked(connID, bucket string) int {
	return slices.IndexFunc(v.defaults, func(d Default) bool {
		return d.ConnID == connID && d.Bucket == bucket
	})
}

func (v *Vault) saveLocked() error {
	f := fileFormat{Version: fileVersion, Keys: v.keys, Defaults: v.defaults}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(v.path, append(data, '\n'))
}

// decode reads a key written as base64 (standard or URL alphabet, padded or
// not) or as hex. Whitespace anywhere is ignored: keys get copied out of
// wrapped text. A text that decodes, but not to a whole key, gives the bytes
// of the first encoding that reads it and the length problem.
func decode(text string) ([]byte, string, Problem, bool) {
	text = strings.Join(strings.Fields(text), "")
	if text == "" {
		return nil, "", Problem{Field: "key", Reason: ProblemMaterialRequired}, true
	}
	decoders := []struct {
		format string
		decode func(string) ([]byte, error)
	}{
		{formatHex, hex.DecodeString},
		{formatBase64, base64.StdEncoding.DecodeString},
		{formatBase64, base64.RawStdEncoding.DecodeString},
		{formatBase64, base64.URLEncoding.DecodeString},
		{formatBase64, base64.RawURLEncoding.DecodeString},
	}
	var (
		partial []byte
		format  string
	)
	for _, d := range decoders {
		raw, err := d.decode(text)
		if err != nil {
			continue
		}
		if len(raw) == source.CustomerKeySize {
			return raw, d.format, Problem{}, false
		}
		if format == "" {
			partial, format = raw, d.format
		}
	}
	if format == "" {
		return nil, "", Problem{Field: "key", Reason: ProblemMaterialEncoding}, true
	}
	return partial, format, Problem{
		Field: "key", Reason: ProblemMaterialLength,
		Params: map[string]any{
			"format": format, "bits": len(partial) * 8, "wantBits": source.CustomerKeySize * 8,
		},
	}, true
}

const (
	formatHex    = "hex"
	formatBase64 = "base64"
)

func keyNotFound(id string) error {
	return rpc.Errorf(rpc.KindNotFound, "encryption key %s not found", id)
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
