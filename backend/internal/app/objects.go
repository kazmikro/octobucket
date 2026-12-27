package app

import (
	"context"
	"errors"
	"strings"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/encryption"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

type listParams struct {
	bucketRef

	Prefix    string `json:"prefix"`
	Recursive bool   `json:"recursive"`
	// Search lists every object under Prefix whose key goes on with it,
	// at any depth.
	Search string `json:"search,omitempty"`
	// List is a key list (parseKeyList) from the root: Prefix, Recursive
	// and Search do not apply.
	List      string `json:"list,omitempty"`
	PageToken string `json:"pageToken,omitempty"`
	PageSize  int    `json:"pageSize,omitempty"`
}

// listOrderName: prefixes and objects each come by key, ascending, across
// all pages (source.ObjectPage).
const listOrderName = "name"

// listResult is a page of object.list with what a client needs to present
// it: the order the backend keeps across the whole listing, and whether
// this page ends it (only then do the rows a client holds make the whole
// listing, which it may order any other way).
type listResult struct {
	source.ObjectPage

	Order    string `json:"order"`
	Complete bool   `json:"complete"`
	// Missing are the terms of a key list this page found nothing for.
	Missing []string `json:"missing,omitempty"`
}

type prefixParams struct {
	bucketRef

	Prefix string `json:"prefix"`
}

// folderParams names a new folder: Name in the folder Prefix ("" = the top).
type folderParams struct {
	bucketRef

	Prefix string `json:"prefix"`
	Name   string `json:"name"`
}

type headParams struct {
	objectRef

	// KeyID reads with this saved key instead of the bucket's default.
	KeyID string `json:"keyId,omitempty"`
}

type deleteParams struct {
	bucketRef

	Keys     []string `json:"keys"`
	Prefixes []string `json:"prefixes"`
	OpID     string   `json:"opId,omitempty"`
}

// The bucket of the methods of the browser is checked where the kind of the
// connection is known (storage.Opener): kinds without buckets have none.

func (p listParams) Validate() error {
	if err := required("connectionId", p.ConnID); err != nil {
		return err
	}
	if p.List != "" && p.Search != "" {
		return rpc.InvalidParamsf("list and search exclude each other")
	}
	return nil
}

func (p prefixParams) Validate() error { return required("connectionId", p.ConnID) }

func (p folderParams) Validate() error { return required("connectionId", p.ConnID) }

func (p headParams) Validate() error {
	return firstErr(required("connectionId", p.ConnID), required("key", p.Key))
}

func (p deleteParams) Validate() error {
	if err := required("connectionId", p.ConnID); err != nil {
		return err
	}
	if len(p.Keys)+len(p.Prefixes) == 0 {
		return rpc.InvalidParamsf("nothing to delete")
	}
	return nil
}

var (
	_ rpc.Validator = (*deleteParams)(nil)
	_ rpc.Validator = (*folderParams)(nil)
	_ rpc.Validator = (*headParams)(nil)
	_ rpc.Validator = (*listParams)(nil)
	_ rpc.Validator = (*prefixParams)(nil)
)

func (a *App) registerObjects() {
	s := a.srv

	s.Handle("object.list", inObjects(a, a.listObjects))
	s.Handle("object.head", inObjects(a, a.headObject))
	s.Handle("object.createFolder", inObjects(a, a.createFolder))
	s.Handle("object.checkFolderName", rpc.Typed(a.checkFolderName))
	s.Handle("object.checkList", rpc.Typed(a.checkList))
	s.Handle("object.count", inObjects(a, a.countObjects))
	s.Handle("object.delete", a.counted(opDelete, inObjects(a, a.deleteObjects)))
	s.Handle("object.exportList", inObjects(a, a.exportList))
}

// listObjects returns one page, with what earlier checks remembered about the
// encryption of its objects where the connection has customer keys.
func (a *App) listObjects(ctx context.Context, objs source.Objects, p listParams) (listResult, error) {
	if p.List != "" {
		return a.listByKeys(ctx, objs, p)
	}
	page, err := a.listPage(ctx, objs, p)
	return listResult{ObjectPage: page, Order: listOrderName, Complete: page.NextToken == ""}, err
}

// listRequest is what a listing asks of the storage: a search is the keys
// that begin with the prefix and the text, at any depth.
func (p listParams) listRequest() source.ListRequest {
	r := source.ListRequest{
		Prefix: p.Prefix, Recursive: p.Recursive, Token: p.PageToken, PageSize: p.PageSize,
	}
	if p.Search != "" {
		r.Prefix, r.Recursive = p.Prefix+p.Search, true
	}
	return r
}

func (a *App) listPage(ctx context.Context, objs source.Objects, p listParams) (source.ObjectPage, error) {
	page, err := objs.List(ctx, p.listRequest())
	if err != nil {
		return page, err
	}
	return page, a.markEncryption(ctx, p.bucketRef, page.Objects)
}

// markEncryption sets on objects what earlier checks remembered about their
// encryption, where the connection has customer keys.
func (a *App) markEncryption(ctx context.Context, ref bucketRef, objects []source.Object) error {
	if keys, err := a.customerKeys(ref.ConnID); err != nil || !keys {
		return err
	}
	checked := make([]encryption.Object, 0, len(objects))
	for _, o := range objects {
		checked = append(checked, encryption.Object{Key: o.Key, ETag: o.ETag, Modified: o.LastModified})
	}
	known := a.known(ctx, ref, checked)
	for i, o := range objects {
		if enc, ok := known[catalog.Ref{Key: o.Key}]; ok {
			objects[i].Encryption = &enc
		}
	}
	return nil
}

// headObject reads an object, where the connection has customer keys with
// the key readAccess chooses, and remembers what it showed.
func (a *App) headObject(ctx context.Context, objs source.Objects, p headParams) (source.ObjectInfo, error) {
	ref := source.ObjectRef{Key: p.Key, VersionID: p.VersionID}
	keys, err := a.customerKeys(p.ConnID)
	if err != nil {
		return source.ObjectInfo{}, err
	}
	if !keys {
		return objs.Head(ctx, ref, source.ReadOptions{})
	}
	key, keyID, release, err := a.readAccess(ctx, objs.Head, p.ConnID, p.Bucket, ref, p.KeyID)
	if err != nil {
		return source.ObjectInfo{}, err
	}
	defer release()
	info, err := objs.Head(ctx, ref, source.ReadOptions{CustomerKey: key})
	if err != nil {
		return info, err
	}
	info.Encryption.KeyID = keyID
	a.note(ctx, p.objectRef, info, keyID)
	return info, nil
}

// folderName is the name of a new folder as the kind of the connection takes
// it: trimmed, one element, and one the kind keeps as it is (S3: a literal
// key element; a path element: not "." or ".." and without "\").
func (a *App) folderName(p folderParams) (string, error) {
	c, err := a.conns.Get(p.ConnID)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(p.Name)
	switch {
	case name == "":
		return "", rpc.Problemf("name", source.ProblemFolderNameEmpty, "the folder name is empty")
	case strings.Contains(name, "/"):
		return "", rpc.Problemf("name", source.ProblemFolderNameSlash, "the folder name contains /")
	}
	kept, err := a.conns.NormalizeTypedPrefix(c, name)
	if err != nil && !errors.Is(err, source.ErrPathOutside) && !errors.Is(err, source.ErrPrefixUnsupported) {
		return "", err
	}
	if err != nil || kept != name {
		return "", rpc.Problemf("name", source.ProblemFolderNameUnsupported,
			"the storage cannot keep the folder name %q as it is", name)
	}
	return name, nil
}

// checkFolderName applies the name rules of createFolder; no request is made.
func (a *App) checkFolderName(_ context.Context, p folderParams) (check, error) {
	_, err := a.folderName(p)
	return checkOf(err)
}

// createFolder makes the folder, encrypted with the bucket's key where the
// connection has customer keys.
func (a *App) createFolder(
	ctx context.Context, objs source.Objects, p folderParams,
) (map[string]string, error) {
	name, err := a.folderName(p)
	if err != nil {
		return nil, err
	}
	if err := source.CheckWrites(ctx, objs); err != nil {
		return nil, err
	}
	keys, err := a.customerKeys(p.ConnID)
	if err != nil {
		return nil, err
	}
	var (
		wo    source.WriteOptions
		keyID string
	)
	if keys {
		var release func()
		wo.CustomerKey, keyID, release, err = a.writeAccess(ctx, p.ConnID, p.Bucket, "")
		if err != nil {
			return nil, err
		}
		defer release()
	}
	key, w, err := objs.CreateFolder(ctx, folderIn(p.Prefix, name), wo)
	if err != nil {
		return nil, err
	}
	if keys {
		a.noteWritten(ctx, p.bucketRef, catalog.Ref{Key: key}, w.ETag, keyID, w.WithoutKey)
	}
	return map[string]string{"key": key}, nil
}

// folderIn is the key prefix of the folder name in the folder parent.
func folderIn(parent, name string) string {
	if parent != "" && !strings.HasSuffix(parent, "/") {
		parent += "/"
	}
	return parent + name + "/"
}

type countResult struct {
	Objects int64 `json:"objects"`
	Bytes   int64 `json:"bytes"`
	// DeleteReason is why object.delete would not delete the folder (a
	// problem code), "" when it would.
	DeleteReason string `json:"deleteReason,omitempty"`
}

// folderDeleteChecker is the Objects of a storage that cannot delete every
// folder (fsops on SFTP).
type folderDeleteChecker interface {
	CheckDeleteFolder(ctx context.Context, prefix string) (string, error)
}

func (a *App) countObjects(ctx context.Context, objs source.Objects, p prefixParams) (countResult, error) {
	u, err := storage.Count(ctx, objs, p.Prefix)
	if err != nil {
		return countResult{}, err
	}
	res := countResult{Objects: u.Objects, Bytes: u.Bytes}
	if c, ok := objs.(folderDeleteChecker); ok && strings.HasSuffix(p.Prefix, "/") {
		if res.DeleteReason, err = c.CheckDeleteFolder(ctx, p.Prefix); err != nil {
			return countResult{}, err
		}
	}
	return res, nil
}

// deleteObjects deletes objects and folders with everything in them, going on
// past the ones that fail. An error that stops it carries what was done
// before (data.partial), unless nothing was.
func (a *App) deleteObjects(
	ctx context.Context, objs source.Objects, p deleteParams,
) (source.DeleteResult, error) {
	res, err := objs.Delete(ctx, p.Keys, p.Prefixes, a.progressNotifier(p.OpID))
	if err != nil && (res.Deleted > 0 || res.Failed > 0) {
		return res, rpc.WithPartial(err, res)
	}
	return res, err
}
