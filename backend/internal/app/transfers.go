package app

import (
	"context"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
	"octobucket/backend/internal/transfer"
)

type uploadParams struct {
	bucketRef

	// Prefix is the folder the file or directory goes into ("" = the top).
	Prefix    string `json:"prefix"`
	LocalPath string `json:"localPath,omitempty"`
	// LocalPaths uploads several files and directories in one request (a
	// batch), instead of LocalPath: the answer collects the conflicts and
	// the refusals of them all.
	LocalPaths []string `json:"localPaths,omitempty"`
	// OnConflict is what to do with existing keys: "ask" (default), "skip"
	// or "replace".
	OnConflict string `json:"onConflict,omitempty"`
	// KeyID encrypts with this saved key instead of the bucket's key.
	KeyID string `json:"keyId,omitempty"`
}

func (p uploadParams) Validate() error {
	if err := required("connectionId", p.ConnID); err != nil {
		return err
	}
	if (p.LocalPath == "") == (len(p.LocalPaths) == 0) {
		return rpc.InvalidParamsf("give localPath or localPaths")
	}
	return nil
}

type downloadParams struct {
	objectRef

	// Folder is where the file goes; the backend picks a free name in it.
	Folder string `json:"folder"`
	// KeyID decrypts with this saved key instead of the bucket's key.
	KeyID string `json:"keyId,omitempty"`
}

func (p downloadParams) Validate() error {
	return firstErr(required("connectionId", p.ConnID), required("key", p.Key),
		required("folder", p.Folder))
}

type downloadFolderParams struct {
	bucketRef

	// Prefix is the folder to download, ending in "/".
	Prefix string `json:"prefix"`
	// Folder is where the folder goes; the backend picks a free name in it.
	Folder string `json:"folder"`
}

func (p downloadFolderParams) Validate() error {
	return firstErr(required("connectionId", p.ConnID), required("prefix", p.Prefix),
		required("folder", p.Folder))
}

var (
	_ rpc.Validator = (*downloadParams)(nil)
	_ rpc.Validator = (*downloadFolderParams)(nil)
	_ rpc.Validator = (*uploadParams)(nil)
)

func (a *App) registerTransfers() {
	s := a.srv

	s.Handle("transfer.upload", rpc.Typed(a.uploadRequest))
	s.Handle("transfer.download", rpc.Typed(a.download))
	s.Handle("transfer.downloadFolder", rpc.Typed(a.downloadFolder))
	s.Handle("transfer.cancel", rpc.Typed(a.cancelTransfer))
	s.Handle("transfer.list", rpc.Typed(a.listTransfers))
	s.Handle("transfer.clearFinished", rpc.Typed(a.clearFinishedTransfers))
}

func (a *App) uploadRequest(ctx context.Context, p uploadParams) (any, error) {
	r, release, err := a.uploadOptions(ctx, p)
	if err != nil {
		if len(p.LocalPaths) != 0 {
			return transfer.RefusedBatch(p.LocalPaths, err), nil
		}
		return nil, err
	}
	defer release()
	if len(p.LocalPaths) != 0 {
		return a.transfers.UploadBatch(ctx, r, p.LocalPaths)
	}
	return a.transfers.Upload(ctx, r)
}

// uploadOptions returns the request of an upload and the release of the key
// it holds while the request is planned; each transfer it queues holds the
// key again until it ends.
func (a *App) uploadOptions(
	ctx context.Context, p uploadParams,
) (transfer.UploadRequest, func(), error) {
	conn, err := a.storage.PerCall(ctx, p.ConnID)
	if err != nil {
		return transfer.UploadRequest{}, nil, err
	}
	r := transfer.UploadRequest{
		ConnID: p.ConnID, Bucket: p.Bucket, Prefix: p.Prefix, LocalPath: p.LocalPath,
		OnConflict: p.OnConflict, Addressing: conn.Addressing(),
		Open: func(ctx context.Context) (source.Objects, error) { return conn.Objects(ctx, p.Bucket) },
	}
	if conn.Addressing() == source.AddressingPaths {
		if p.KeyID != "" {
			return transfer.UploadRequest{}, nil, rpc.InvalidParamsf("the connection has no encryption keys")
		}
		return r, holdNothing, nil
	}
	if p.Bucket == "" {
		return transfer.UploadRequest{}, nil, rpc.InvalidParamsf("bucket is required")
	}
	key, keyID, release, err := a.writeAccess(ctx, p.ConnID, p.Bucket, p.KeyID)
	if err != nil {
		return transfer.UploadRequest{}, nil, err
	}
	r.Write = source.WriteOptions{CustomerKey: key}
	r.Hold = a.holdAgain(keyID)
	r.Uploaded = func(key string, w source.Written) {
		a.noteWritten(ctx, p.bucketRef, catalog.Ref{Key: key, VersionID: w.VersionID}, w.ETag, keyID,
			w.WithoutKey)
	}
	return r, release, nil
}

func (a *App) download(ctx context.Context, p downloadParams) (transfer.View, error) {
	conn, err := a.storage.PerCall(ctx, p.ConnID)
	if err != nil {
		return transfer.View{}, err
	}
	r := transfer.DownloadRequest{
		ConnID: p.ConnID, Bucket: p.Bucket, Key: p.Key, VersionID: p.VersionID, Folder: p.Folder,
		Open: func(ctx context.Context) (source.Objects, error) { return conn.Objects(ctx, p.Bucket) },
	}
	if conn.Addressing() == source.AddressingPaths {
		if p.KeyID != "" {
			return transfer.View{}, rpc.InvalidParamsf("the connection has no encryption keys")
		}
		r.Open = func(ctx context.Context) (source.Objects, error) {
			if p.Bucket != "" || p.VersionID != "" {
				return nil, rpc.InvalidParamsf("the connection has no buckets or versions")
			}
			return conn.Objects(ctx, "")
		}
		return a.transfers.Download(ctx, r)
	}
	if p.Bucket == "" {
		return transfer.View{}, rpc.InvalidParamsf("bucket is required")
	}
	objs, err := conn.Objects(ctx, p.Bucket)
	if err != nil {
		return transfer.View{}, err
	}
	defer objs.Close()
	ref := source.ObjectRef{Key: p.Key, VersionID: p.VersionID}
	key, keyID, release, err := a.readAccess(ctx, objs.Head, p.ConnID, p.Bucket, ref, p.KeyID)
	if err != nil {
		return transfer.View{}, err
	}
	defer release()
	r.Read = source.ReadOptions{CustomerKey: key}
	r.Hold = a.holdAgain(keyID)
	r.Found = func(info source.ObjectInfo) { a.note(ctx, p.objectRef, info, keyID) }
	return a.transfers.Download(ctx, r)
}

func (a *App) cancelTransfer(_ context.Context, p idParams) (rpc.Empty, error) {
	return rpc.Empty{}, a.transfers.Cancel(p.ID)
}

func (a *App) listTransfers(context.Context, rpc.Empty) (items[transfer.View], error) {
	return newItems(a.transfers.List()), nil
}

func (a *App) clearFinishedTransfers(context.Context, rpc.Empty) (items[transfer.View], error) {
	return newItems(a.transfers.ClearFinished()), nil
}

func (a *App) downloadFolder(ctx context.Context, p downloadFolderParams) (transfer.FolderResult, error) {
	conn, err := a.storage.PerCall(ctx, p.ConnID)
	if err != nil {
		return transfer.FolderResult{}, err
	}
	r := transfer.DownloadFolderRequest{
		ConnID: p.ConnID, Bucket: p.Bucket, Prefix: p.Prefix, Folder: p.Folder,
		Open: func(ctx context.Context) (source.Objects, error) { return conn.Objects(ctx, p.Bucket) },
		List: listTree,
	}
	if conn.Addressing() == source.AddressingPaths {
		if p.Bucket != "" {
			return transfer.FolderResult{}, rpc.InvalidParamsf("the connection has no buckets")
		}
		return a.transfers.DownloadFolder(ctx, r)
	}
	if p.Bucket == "" {
		return transfer.FolderResult{}, rpc.InvalidParamsf("bucket is required")
	}
	// Each object is read as transfer.download would read it alone; the key
	// is held while it downloads.
	r.Access = func(ctx context.Context, objs source.Objects, key string) (transfer.ObjectAccess, error) {
		ref := source.ObjectRef{Key: key}
		k, keyID, release, err := a.readAccess(ctx, objs.Head, p.ConnID, p.Bucket, ref, "")
		if err != nil {
			return transfer.ObjectAccess{}, err
		}
		obj := objectRef{bucketRef: p.bucketRef, Key: key}
		return transfer.ObjectAccess{
			Read:    source.ReadOptions{CustomerKey: k},
			Found:   func(info source.ObjectInfo) { a.note(ctx, obj, info, keyID) },
			Release: release,
		}, nil
	}
	return a.transfers.DownloadFolder(ctx, r)
}

// listTree lists every object under prefix with the folders in it: those of
// a storage with paths as well, empty ones included.
func listTree(ctx context.Context, objs source.Objects, prefix string, page func([]source.Object) error) error {
	if t, ok := objs.(fsops.CopyView); ok {
		return t.ListTree(ctx, prefix, page)
	}
	return storage.ListAll(ctx, objs, prefix, page)
}
