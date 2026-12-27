package app

import (
	"context"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// keyAccess returns the material of a saved key, held (keys.Vault.Hold)
// until release: the caller releases it once what it wrote with the key is
// recorded.
func (a *App) keyAccess(
	ctx context.Context, keyID string,
) (key *source.CustomerKey, release func(), err error) {
	k, release, err := a.keys.HoldMaterial(ctx, keyID)
	if err != nil {
		return nil, holdNothing, err
	}
	return &k, release, nil
}

// holdNothing is the release of an access without a key.
func holdNothing() {}

// holdAgain is a transfer.Hold: each queued transfer holds the key again,
// before the request lets its own hold go.
func (a *App) holdAgain(keyID string) func() func() {
	if keyID == "" {
		return nil
	}
	return func() func() {
		release, err := a.keys.Hold(keyID)
		if err != nil {
			// The request holds the key: it cannot be gone.
			a.log.Error("cannot hold a held key", "err", err)
			return holdNothing
		}
		return release
	}
}

// headFunc reads the properties of an object of a bucket (Objects.Head).
type headFunc func(ctx context.Context, ref source.ObjectRef, o source.ReadOptions) (source.ObjectInfo, error)

// readAccess decides how to read an object: with the key the request names,
// else with the key remembered for it, else without a key, else — when the
// object turns out to need one — with the key of its bucket (asked through
// head). Only that one key is tried. key is nil and usedKeyID "" for plain
// access. release (never nil) ends the hold of the key (keyAccess).
func (a *App) readAccess(
	ctx context.Context, head headFunc, connID, bucket string, ref source.ObjectRef, keyID string,
) (key *source.CustomerKey, usedKeyID string, release func(), err error) {
	if keyID == "" {
		keyID = a.rememberedKey(ctx, connID, bucket, ref)
	}
	if keyID == "" {
		keyID = a.keys.DefaultFor(connID, bucket).KeyID
		if keyID == "" {
			return nil, "", holdNothing, nil
		}
		_, err := head(ctx, ref, source.ReadOptions{})
		if err == nil || rpc.AsError(err).Kind() != rpc.KindKeyRequired {
			// Readable as is, or failing for another reason that the
			// operation itself will report.
			return nil, "", holdNothing, nil
		}
	}
	key, release, err = a.keyAccess(ctx, keyID)
	return key, keyID, release, err
}

// rememberedKey returns the saved key a user chose for the object ("" if none).
func (a *App) rememberedKey(ctx context.Context, connID, bucket string, ref source.ObjectRef) string {
	r := catalog.Ref{Key: ref.Key, VersionID: ref.VersionID}
	id, err := a.catalog.KeyFor(ctx, connID, bucket, r)
	if err != nil {
		a.log.Warn("cannot read the catalog", "err", err)
	}
	return id
}

// writeAccess returns the key new objects of a bucket are encrypted with:
// the one the request names, else the bucket's key. A bucket with a key
// never gets an unencrypted object by omission. usedKeyID
// is "" for plain access. release as of readAccess.
func (a *App) writeAccess(
	ctx context.Context, connID, bucket, keyID string,
) (key *source.CustomerKey, usedKeyID string, release func(), err error) {
	if keyID == "" {
		keyID = a.keys.DefaultFor(connID, bucket).KeyID
	}
	if keyID == "" {
		return nil, "", holdNothing, nil
	}
	key, release, err = a.keyAccess(ctx, keyID)
	return key, keyID, release, err
}

func (a *App) jobWrote(ctx context.Context, connID, bucket, key, keyID string) {
	a.noteWritten(ctx, bucketRef{ConnID: connID, Bucket: bucket}, catalog.Ref{Key: key}, "", keyID, false)
}
