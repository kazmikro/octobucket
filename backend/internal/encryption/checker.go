// Package encryption finds out how objects are encrypted. A listing does
// not say, so every answer costs a HEAD request (two for an object under a
// customer key); the catalog keeps the answers, and they stay valid for as
// long as the listing shows the same ETag and modification time.
package encryption

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Object is an object as a listing shows it.
type Object struct {
	Key       string
	VersionID string
	ETag      string
	Modified  time.Time
}

func (o Object) ref() catalog.Ref { return catalog.Ref{Key: o.Key, VersionID: o.VersionID} }

// Result is the outcome for one object: Encryption, or Error when the
// object could not be examined (nothing is remembered then).
type Result struct {
	Key        string             `json:"key"`
	VersionID  string             `json:"versionId,omitempty"`
	Encryption *source.Encryption `json:"encryption,omitempty"`
	Error      *rpc.Error         `json:"error,omitempty"`
	// Cached is set when the answer came from the catalog, without a request.
	Cached bool `json:"cached,omitempty"`
}

// HeadFunc reads the properties of an object of a connection, with a
// customer key or without (nil).
type HeadFunc func(
	ctx context.Context, connID, bucket string, ref source.ObjectRef, key *source.CustomerKey,
) (source.ObjectInfo, error)

// Checker examines objects through head and remembers the answers.
type Checker struct {
	catalog *catalog.Catalog
	vault   *keys.Vault
	head    HeadFunc
}

func NewChecker(c *catalog.Catalog, v *keys.Vault, head HeadFunc) *Checker {
	return &Checker{catalog: c, vault: v, head: head}
}

// ReadKey returns the saved key to try for an object that needs one: the
// key remembered for it, else the key of its bucket ("" if
// there is none). No other key is ever tried.
func (ch *Checker) ReadKey(ctx context.Context, connID, bucket string, r catalog.Ref) string {
	if id, err := ch.catalog.KeyFor(ctx, connID, bucket, r); err == nil && id != "" {
		return id
	}
	return ch.vault.DefaultFor(connID, bucket).KeyID
}

// usable reports whether a remembered answer still holds for o.
func (ch *Checker) usable(
	ctx context.Context, connID, bucket string, e catalog.Entry, o Object,
) bool {
	if !e.Fresh(o.ETag, o.Modified) {
		return false
	}
	switch e.Mode {
	case source.EncryptionNoKey, source.EncryptionKeyMismatch:
		// Worth another look once a different key would be tried.
		return e.TriedKeyID == ch.ReadKey(ctx, connID, bucket, o.ref())
	}
	return true
}

// Known returns what the catalog can say about objs without any request.
func (ch *Checker) Known(
	ctx context.Context, connID, bucket string, objs []Object,
) (map[catalog.Ref]source.Encryption, error) {
	if len(objs) == 0 {
		return nil, nil
	}
	first, last := objs[0].Key, objs[0].Key
	for _, o := range objs {
		first, last = min(first, o.Key), max(last, o.Key)
	}
	entries, err := ch.catalog.Range(ctx, connID, bucket, first, last)
	if err != nil {
		return nil, err
	}
	out := make(map[catalog.Ref]source.Encryption, len(objs))
	var adopted []catalog.Entry
	for _, o := range objs {
		e, ok := entries[o.ref()]
		if !ok || !ch.usable(ctx, connID, bucket, e, o) {
			continue
		}
		out[o.ref()] = status(e)
		if e.Modified.IsZero() && !o.Modified.IsZero() && o.VersionID == "" {
			e.Modified = o.Modified
			adopted = append(adopted, e)
		}
	}
	return out, ch.catalog.Put(ctx, connID, bucket, adopted)
}

// Check answers for every object of objs, from the catalog where it can
// and with up to parallel requests at a time otherwise. refresh ignores the
// catalog. requests is the number of HEAD requests made.
func (ch *Checker) Check(
	ctx context.Context, connID, bucket string, objs []Object, refresh bool, parallel int,
) (results []Result, requests int, err error) {
	known := make(map[catalog.Ref]source.Encryption)
	if !refresh {
		if known, err = ch.Known(ctx, connID, bucket, objs); err != nil {
			return nil, 0, err
		}
	}
	results = make([]Result, len(objs))
	var (
		count   atomic.Int64
		mu      sync.Mutex
		entries []catalog.Entry
		wg      sync.WaitGroup
	)
	sem := make(chan struct{}, max(1, parallel))
	for i, o := range objs {
		results[i] = Result{Key: o.Key, VersionID: o.VersionID}
		if enc, ok := known[o.ref()]; ok {
			results[i].Encryption, results[i].Cached = &enc, true
			continue
		}
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[i].Error = rpc.AsError(ctx.Err())
				return
			}
			defer func() { <-sem }()
			e, err := ch.examine(ctx, connID, bucket, o, &count)
			if err != nil {
				results[i].Error = rpc.AsError(err)
				return
			}
			enc := status(e)
			results[i].Encryption = &enc
			mu.Lock()
			entries = append(entries, e)
			mu.Unlock()
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, int(count.Load()), err
	}
	return results, int(count.Load()), ch.catalog.Put(ctx, connID, bucket, entries)
}

// examine asks the server: without a key first, and with the one key of
// ReadKey when the object turns out to need a key.
func (ch *Checker) examine(
	ctx context.Context, connID, bucket string, o Object, count *atomic.Int64,
) (catalog.Entry, error) {
	e := catalog.Entry{Ref: o.ref(), ETag: o.ETag, Modified: o.Modified}
	ref := source.ObjectRef{Key: o.Key, VersionID: o.VersionID}
	count.Add(1)
	info, err := ch.head(ctx, connID, bucket, ref, nil)
	if err == nil {
		return found(e, info, ""), nil
	}
	if rpc.AsError(err).Kind() != rpc.KindKeyRequired {
		return e, err
	}
	keyID := ch.ReadKey(ctx, connID, bucket, o.ref())
	if keyID == "" {
		e.Mode = source.EncryptionNoKey
		return e, nil
	}
	key, err := ch.vault.Material(ctx, keyID)
	if err != nil {
		return e, err
	}
	count.Add(1)
	info, err = ch.head(ctx, connID, bucket, ref, &key)
	switch {
	case err == nil:
		return found(e, info, keyID), nil
	case rpc.AsError(err).Kind() == rpc.KindKeyMismatch:
		e.Mode, e.TriedKeyID = source.EncryptionKeyMismatch, keyID
		return e, nil
	}
	return e, err
}

// Verify reads an object with one chosen key and remembers the answer.
// remember also makes the key the one to use for this object from now on.
func (ch *Checker) Verify(
	ctx context.Context, connID, bucket string, r catalog.Ref, keyID string, remember bool,
) (source.Encryption, error) {
	key, err := ch.vault.Material(ctx, keyID)
	if err != nil {
		return source.Encryption{}, err
	}
	ref := source.ObjectRef{Key: r.Key, VersionID: r.VersionID}
	info, err := ch.head(ctx, connID, bucket, ref, &key)
	if err != nil {
		return source.Encryption{}, err
	}
	if remember {
		if err := ch.catalog.RememberKey(ctx, connID, bucket, r, keyID); err != nil {
			return source.Encryption{}, rpc.Errorf(rpc.KindInternal, "cannot save the key choice: %v", err)
		}
	}
	e := found(catalog.Entry{Ref: r}, info, keyID)
	return status(e), ch.catalog.Put(ctx, connID, bucket, []catalog.Entry{e})
}

// Note remembers what a HEAD made for another purpose has shown. keyID is
// the saved key it was read with ("" for none).
func (ch *Checker) Note(
	ctx context.Context, connID, bucket string, r catalog.Ref, info source.ObjectInfo, keyID string,
) error {
	e := found(catalog.Entry{Ref: r}, info, keyID)
	return ch.catalog.Put(ctx, connID, bucket, []catalog.Entry{e})
}

// NoteUpload remembers an object this application has just written with a
// saved key. withoutKey: the storage kept it unencrypted (Written.WithoutKey),
// so no key is remembered for it and it is known as plain.
func (ch *Checker) NoteUpload(
	ctx context.Context, connID, bucket string, r catalog.Ref, etag, keyID string, withoutKey bool,
) error {
	if !withoutKey {
		e := catalog.Entry{Ref: r, ETag: etag, Mode: source.EncryptionCustomerKey, KeyID: keyID}
		return ch.catalog.RecordWrite(ctx, connID, bucket, e)
	}
	if err := ch.catalog.RecordWrite(ctx, connID, bucket, catalog.Entry{Ref: r}); err != nil {
		return err
	}
	plain := []catalog.Entry{{Ref: catalog.Ref{Key: r.Key}, ETag: etag, Mode: source.EncryptionNotDetected}}
	if r.VersionID != "" {
		plain = append(plain, catalog.Entry{Ref: r, ETag: etag, Mode: source.EncryptionNotDetected})
	}
	return ch.catalog.Put(ctx, connID, bucket, plain)
}

// found fills e from a successful HEAD. An entry without an ETag takes the
// one of the HEAD; its time stays unset (a HEAD has seconds, a listing
// milliseconds) until a listing supplies it.
func found(e catalog.Entry, info source.ObjectInfo, keyID string) catalog.Entry {
	if e.ETag == "" {
		e.ETag = info.ETag
	}
	e.Mode, e.KMSKeyID = info.Encryption.Mode, info.Encryption.KMSKeyID
	if e.Mode == source.EncryptionCustomerKey {
		e.KeyID = keyID
	}
	return e
}

func status(e catalog.Entry) source.Encryption {
	enc := source.Encryption{Mode: e.Mode, KMSKeyID: e.KMSKeyID, KeyID: e.KeyID}
	if e.Mode == source.EncryptionKeyMismatch {
		enc.KeyID = e.TriedKeyID
	}
	return enc
}

// Found is an object with a remembered answer.
type Found struct {
	Key        string            `json:"key"`
	Encryption source.Encryption `json:"encryption"`
}

// Summary counts the remembered answers of the current objects under prefix
// by mode. It makes no request and does not know how many objects exist.
func (ch *Checker) Summary(ctx context.Context, connID, bucket, prefix string) (map[string]int, error) {
	return ch.catalog.Summary(ctx, connID, bucket, prefix)
}

// Find lists up to limit objects under prefix remembered with the given
// mode, in key order after the key `after`.
func (ch *Checker) Find(
	ctx context.Context, connID, bucket, prefix, mode, after string, limit int,
) ([]Found, error) {
	entries, err := ch.catalog.Find(ctx, connID, bucket, prefix, mode, after, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Found, 0, len(entries))
	for _, e := range entries {
		out = append(out, Found{Key: e.Key, Encryption: status(e)})
	}
	return out, nil
}

// needKeyModes are the remembered answers of objects that open only with a
// customer key.
var needKeyModes = []string{
	source.EncryptionCustomerKey, source.EncryptionNoKey, source.EncryptionKeyMismatch,
}

// NeedingKey is what the catalog remembers of the current objects under a
// prefix that open only with a customer key.
type NeedingKey struct {
	Count int
	// Examples are up to the asked number of their keys, in key order.
	Examples []string
}

// NeedingKey counts the remembered current objects under prefix that open
// only with a customer key. When there are at most recheck of them, each is
// asked again first: one deleted since is forgotten, one rewritten without
// a customer key is remembered as it is now. An object that cannot be asked
// stays counted, and more than recheck objects are counted as remembered:
// a stale answer refuses rather than allows.
func (ch *Checker) NeedingKey(
	ctx context.Context, connID, bucket, prefix string, recheck, examples int,
) (NeedingKey, error) {
	n, err := ch.countNeedingKey(ctx, connID, bucket, prefix)
	if err != nil || n == 0 {
		return NeedingKey{}, err
	}
	if n <= recheck {
		if n, err = ch.recheck(ctx, connID, bucket, prefix, recheck); err != nil || n == 0 {
			return NeedingKey{}, err
		}
	}
	var keys []string
	for _, mode := range needKeyModes {
		entries, err := ch.catalog.Find(ctx, connID, bucket, prefix, mode, "", examples)
		if err != nil {
			return NeedingKey{}, err
		}
		for _, e := range entries {
			keys = append(keys, e.Key)
		}
	}
	slices.Sort(keys)
	return NeedingKey{Count: n, Examples: keys[:min(len(keys), examples)]}, nil
}

func (ch *Checker) countNeedingKey(ctx context.Context, connID, bucket, prefix string) (int, error) {
	counts, err := ch.catalog.Summary(ctx, connID, bucket, prefix)
	if err != nil {
		return 0, err
	}
	var n int
	for _, mode := range needKeyModes {
		n += counts[mode]
	}
	return n, nil
}

const recheckParallel = 4

// recheck asks again for the remembered objects under prefix that need a
// customer key (at most limit of each mode) and returns how many remain.
func (ch *Checker) recheck(
	ctx context.Context, connID, bucket, prefix string, limit int,
) (int, error) {
	var objs []Object
	for _, mode := range needKeyModes {
		entries, err := ch.catalog.Find(ctx, connID, bucket, prefix, mode, "", limit)
		if err != nil {
			return 0, err
		}
		for _, e := range entries {
			objs = append(objs, Object{Key: e.Key})
		}
	}
	results, _, err := ch.Check(ctx, connID, bucket, objs, true, recheckParallel)
	if err != nil {
		return 0, err
	}
	for _, r := range results {
		if r.Error == nil || r.Error.Kind() != rpc.KindNotFound {
			continue
		}
		// Under the prefix r.Key, from "" to r.Key: that one key only.
		if err := ch.catalog.Prune(ctx, connID, bucket, r.Key, "", r.Key, nil); err != nil {
			return 0, err
		}
	}
	return ch.countNeedingKey(ctx, connID, bucket, prefix)
}
