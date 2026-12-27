package app

import (
	"context"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/encryption"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

type listVersionsParams struct {
	bucketRef

	Prefix    string `json:"prefix"`
	Key       string `json:"key,omitempty"`
	Recursive bool   `json:"recursive"`
	PageToken string `json:"pageToken,omitempty"`
	PageSize  int    `json:"pageSize,omitempty"`
}

type listDeletedParams struct {
	bucketRef

	Prefix    string `json:"prefix"`
	PageToken string `json:"pageToken,omitempty"`
	PageSize  int    `json:"pageSize,omitempty"`
}

type restoreParams struct {
	bucketRef

	Keys []string `json:"keys"`
	OpID string   `json:"opId,omitempty"`
}

func (p restoreParams) Validate() error {
	if err := p.bucketRef.Validate(); err != nil {
		return err
	}
	if len(p.Keys) == 0 {
		return rpc.InvalidParamsf("keys must not be empty")
	}
	return nil
}

// versionParams addresses one version: unlike objectRef, versionId is required.
type versionParams struct {
	objectRef
}

func (p versionParams) Validate() error {
	return firstErr(p.objectRef.Validate(), required("versionId", p.VersionID))
}

type promoteParams struct {
	versionParams

	// KeyID reads (and rewrites) with this saved key instead of the default.
	KeyID string `json:"keyId,omitempty"`
}

var (
	_ rpc.Validator = (*promoteParams)(nil)
	_ rpc.Validator = (*listDeletedParams)(nil)
	_ rpc.Validator = (*listVersionsParams)(nil)
	_ rpc.Validator = (*restoreParams)(nil)
	_ rpc.Validator = (*versionParams)(nil)
)

func (a *App) registerVersions() {
	s := a.srv

	s.Handle("object.listVersions", inVersions(a, a.listVersions))
	s.Handle("object.listDeleted", inVersions(a, a.listDeleted))
	s.Handle("object.restore", a.counted(opRestore, inVersions(a, a.restoreObjects)))
	s.Handle("object.deleteVersion", a.counted(opDelete, inVersions(a, a.deleteVersion)))
	s.Handle("object.promoteVersion", a.counted(opRestore, inVersions(a, a.promoteVersion)))
}

// inVersions adapts a version method: it gets the objects of the bucket of
// its params, open for the duration of the call, where they keep versions.
func inVersions[P bucketScoped, R any](
	a *App, fn func(ctx context.Context, objs storage.Versioned, p P) (R, error),
) rpc.Handler {
	return rpc.Typed(func(ctx context.Context, p P) (R, error) {
		r := p.ref()
		objs, err := a.storage.Versions(ctx, r.ConnID, r.Bucket)
		if err != nil {
			var zero R
			return zero, err
		}
		defer objs.Close()
		return fn(ctx, objs, p)
	})
}

func (a *App) listVersions(
	ctx context.Context, objs storage.Versioned, p listVersionsParams,
) (source.VersionPage, error) {
	page, err := objs.ListVersions(ctx, source.VersionListRequest{
		Prefix: p.Prefix, Key: p.Key, Recursive: p.Recursive, Token: p.PageToken,
		PageSize: p.PageSize,
	})
	if err != nil {
		return page, err
	}
	encObjs := make([]encryption.Object, 0, len(page.Versions))
	for _, v := range page.Versions {
		if !v.IsDeleteMarker {
			encObjs = append(encObjs, encryption.Object{
				Key: v.Key, VersionID: v.VersionID, ETag: v.ETag, Modified: v.LastModified,
			})
		}
	}
	known := a.known(ctx, p.bucketRef, encObjs)
	for i, v := range page.Versions {
		if enc, ok := known[catalog.Ref{Key: v.Key, VersionID: v.VersionID}]; ok {
			page.Versions[i].Encryption = &enc
		}
	}
	return page, nil
}

func (a *App) listDeleted(
	ctx context.Context, objs storage.Versioned, p listDeletedParams,
) (source.DeletedPage, error) {
	return objs.ListDeleted(ctx, source.DeletedListRequest{
		Prefix: p.Prefix, Token: p.PageToken, PageSize: p.PageSize,
	})
}

func (a *App) restoreObjects(
	ctx context.Context, objs storage.Versioned, p restoreParams,
) (source.RestoreResult, error) {
	// Restoring makes objects current again, as writing them would: a
	// bucket that refuses writes would lose them again.
	if err := source.CheckWrites(ctx, objs); err != nil {
		return source.RestoreResult{}, err
	}
	return objs.Restore(ctx, p.Keys, a.progressNotifier(p.OpID))
}

func (a *App) deleteVersion(
	ctx context.Context, objs storage.Versioned, p versionParams,
) (rpc.Empty, error) {
	return rpc.Empty{}, objs.DeleteVersion(ctx, source.ObjectRef{Key: p.Key, VersionID: p.VersionID})
}

func (a *App) promoteVersion(
	ctx context.Context, objs storage.Versioned, p promoteParams,
) (map[string]string, error) {
	if err := source.CheckWrites(ctx, objs); err != nil {
		return nil, err
	}
	ref := source.ObjectRef{Key: p.Key, VersionID: p.VersionID}
	srcKey, srcKeyID, releaseSrc, err := a.readAccess(ctx, objs.Head, p.ConnID, p.Bucket, ref, p.KeyID)
	if err != nil {
		return nil, err
	}
	defer releaseSrc()
	// The new current version is a new object of the bucket: it gets the
	// bucket's key. Without one it keeps the key it was read with.
	dstKey, dstKeyID, releaseDst, err := a.writeAccess(ctx, p.ConnID, p.Bucket, "")
	if err != nil {
		return nil, err
	}
	defer releaseDst()
	if dstKeyID == "" {
		dstKey, dstKeyID = srcKey, srcKeyID
	}
	w, err := objs.PromoteVersion(ctx, ref, source.CopyOptions{
		Read:          source.ReadOptions{CustomerKey: srcKey},
		Write:         source.WriteOptions{CustomerKey: dstKey},
		PartThreshold: a.copyLimit,
	})
	if err == nil {
		a.noteWritten(ctx, p.bucketRef, catalog.Ref{Key: p.Key, VersionID: w.VersionID}, w.ETag, dstKeyID,
			w.WithoutKey)
	}
	return map[string]string{"versionId": w.VersionID}, err
}
