package app

import (
	"context"
	"time"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/encryption"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

const (
	// maxCheckObjects caps one encryption.check: it is meant for the rows a
	// user can see, not for a bucket.
	maxCheckObjects = 200
	// visibleParallel is how many HEAD requests such a check runs at once.
	visibleParallel = 4
)

type checkObject struct {
	Key       string `json:"key"`
	VersionID string `json:"versionId,omitempty"`
	// ETag and LastModified as the listing gave them: they tell whether a
	// remembered answer still describes the object.
	ETag         string    `json:"etag,omitempty"`
	LastModified time.Time `json:"lastModified,omitzero"`
}

type checkParams struct {
	bucketRef

	Objects []checkObject `json:"objects"`
	// Refresh asks the server even for objects with a remembered answer.
	Refresh bool `json:"refresh,omitempty"`
}

func (p checkParams) Validate() error {
	if err := p.bucketRef.Validate(); err != nil {
		return err
	}
	if n := len(p.Objects); n == 0 || n > maxCheckObjects {
		return rpc.InvalidParamsf("objects must hold 1–%d entries", maxCheckObjects)
	}
	for _, o := range p.Objects {
		if o.Key == "" {
			return rpc.InvalidParamsf("an object has no key")
		}
	}
	return nil
}

type checkResult struct {
	Items []encryption.Result `json:"items"`
	// Requests is how many HEAD requests the check made.
	Requests int `json:"requests"`
}

type verifyParams struct {
	objectRef

	KeyID string `json:"keyId"`
	// Remember makes the key the one to read this object or version with.
	Remember bool `json:"remember,omitempty"`
}

func (p verifyParams) Validate() error {
	return firstErr(p.objectRef.Validate(), required("keyId", p.KeyID))
}

type scanParams struct {
	prefixParams

	// Kind is "full" to examine every object or "sample" for a random selection.
	Kind       string `json:"kind"`
	SampleSize int    `json:"sampleSize,omitempty"`
}

type summaryResult struct {
	// Counts are the remembered answers by mode, and Known is their sum. How
	// many objects the prefix holds is not known without listing it.
	Counts map[string]int `json:"counts"`
	Known  int            `json:"known"`
}

type findParams struct {
	prefixParams

	Mode string `json:"mode"`
	// After continues a listing after this key.
	After string `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

func (p findParams) Validate() error {
	return firstErr(p.prefixParams.Validate(), required("mode", p.Mode))
}

type findResult struct {
	Items []encryption.Found `json:"items"`
	// Next is the After of the next page ("" at the end).
	Next string `json:"next"`
}

const (
	defaultFindLimit = 200
	maxFindLimit     = 1000
)

var (
	_ rpc.Validator = (*checkParams)(nil)
	_ rpc.Validator = (*findParams)(nil)
	_ rpc.Validator = (*scanParams)(nil)
	_ rpc.Validator = (*verifyParams)(nil)
)

func (a *App) registerEncryption() {
	s := a.srv

	s.Handle("encryption.check", rpc.Typed(a.checkEncryption))
	s.Handle("encryption.verify", rpc.Typed(a.verifyEncryption))

	s.Handle("encryption.scan.start", rpc.Typed(a.startScan))
	s.Handle("encryption.scan.cancel", rpc.Typed(a.cancelScan))
	s.Handle("encryption.scan.list", rpc.Typed(a.listScans))
	s.Handle("encryption.summary", rpc.Typed(a.encryptionSummary))
	s.Handle("encryption.find", rpc.Typed(a.findEncryption))
}

func (a *App) startScan(_ context.Context, p scanParams) (encryption.Scan, error) {
	if _, err := a.conns.Get(p.ConnID); err != nil {
		return encryption.Scan{}, err
	}
	return a.scanner.Start(encryption.Request{
		ConnID: p.ConnID, Bucket: p.Bucket, Prefix: p.Prefix, Kind: p.Kind, SampleSize: p.SampleSize,
	})
}

func (a *App) cancelScan(_ context.Context, p idParams) (rpc.Empty, error) {
	return rpc.Empty{}, a.scanner.Cancel(p.ID)
}

func (a *App) listScans(context.Context, rpc.Empty) (items[encryption.Scan], error) {
	return newItems(a.scanner.List()), nil
}

func (a *App) encryptionSummary(ctx context.Context, p prefixParams) (summaryResult, error) {
	counts, err := a.checker.Summary(ctx, p.ConnID, p.Bucket, p.Prefix)
	if err != nil {
		return summaryResult{}, err
	}
	res := summaryResult{Counts: counts}
	for _, n := range counts {
		res.Known += n
	}
	return res, nil
}

func (a *App) findEncryption(ctx context.Context, p findParams) (findResult, error) {
	limit := p.Limit
	if limit <= 0 {
		limit = defaultFindLimit
	}
	limit = min(limit, maxFindLimit)
	found, err := a.checker.Find(ctx, p.ConnID, p.Bucket, p.Prefix, p.Mode, p.After, limit)
	if err != nil {
		return findResult{}, err
	}
	res := findResult{Items: found}
	if res.Items == nil {
		res.Items = []encryption.Found{}
	}
	if len(found) == limit {
		res.Next = found[len(found)-1].Key
	}
	return res, nil
}

// listAll is the scanner's listing: every object under a prefix.
func (a *App) listAll(
	ctx context.Context, connID, bucket, prefix string, page func([]encryption.Object) error,
) error {
	return a.listPages(ctx, connID, bucket, prefix, func(p []source.Object) error {
		objs := make([]encryption.Object, 0, len(p))
		for _, o := range p {
			objs = append(objs, encryption.Object{Key: o.Key, ETag: o.ETag, Modified: o.LastModified})
		}
		return page(objs)
	})
}

// listPages calls page with every object under a prefix of a bucket, a
// listing page at a time.
func (a *App) listPages(
	ctx context.Context, connID, bucket, prefix string, page func([]source.Object) error,
) error {
	objs, err := a.bucketObjects(ctx, connID, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	return storage.ListAll(ctx, objs, prefix, page)
}

func (a *App) checkEncryption(ctx context.Context, p checkParams) (checkResult, error) {
	objs := make([]encryption.Object, 0, len(p.Objects))
	for _, o := range p.Objects {
		objs = append(objs, encryption.Object{
			Key: o.Key, VersionID: o.VersionID, ETag: o.ETag, Modified: o.LastModified,
		})
	}
	res, requests, err := a.checker.Check(ctx, p.ConnID, p.Bucket, objs, p.Refresh, visibleParallel)
	if err != nil {
		return checkResult{}, err
	}
	return checkResult{Items: res, Requests: requests}, nil
}

func (a *App) verifyEncryption(
	ctx context.Context, p verifyParams,
) (map[string]source.Encryption, error) {
	r := catalog.Ref{Key: p.Key, VersionID: p.VersionID}
	enc, err := a.checker.Verify(ctx, p.ConnID, p.Bucket, r, p.KeyID, p.Remember)
	if err != nil {
		return nil, err
	}
	return map[string]source.Encryption{"encryption": enc}, nil
}

// head is the checker's way to the server.
func (a *App) head(
	ctx context.Context, connID, bucket string, ref source.ObjectRef, key *source.CustomerKey,
) (source.ObjectInfo, error) {
	objs, err := a.bucketObjects(ctx, connID, bucket)
	if err != nil {
		return source.ObjectInfo{}, err
	}
	defer objs.Close()
	return objs.Head(ctx, ref, source.ReadOptions{CustomerKey: key})
}

// known returns what earlier checks remembered about the objects of a
// listing. The catalog is an aid: when it fails, the listing goes without.
func (a *App) known(
	ctx context.Context, b bucketRef, objs []encryption.Object,
) map[catalog.Ref]source.Encryption {
	known, err := a.checker.Known(ctx, b.ConnID, b.Bucket, objs)
	if err != nil && ctx.Err() == nil {
		a.log.Warn("cannot read the catalog", "err", err)
	}
	return known
}

// noteWritten remembers an object this application has just stored under a
// saved key. ctx may be done already: an upload calls back with the ctx of
// upload.start, cancelled once that request is answered.
func (a *App) noteWritten(
	ctx context.Context, b bucketRef, r catalog.Ref, etag, keyID string, withoutKey bool,
) {
	err := a.checker.NoteUpload(context.WithoutCancel(ctx), b.ConnID, b.Bucket, r, etag, keyID, withoutKey)
	if err != nil {
		a.log.Warn("cannot update the catalog", "err", err)
	}
}

// note remembers what a HEAD made for the user has shown.
func (a *App) note(ctx context.Context, r objectRef, info source.ObjectInfo, keyID string) {
	ref := catalog.Ref{Key: r.Key, VersionID: r.VersionID}
	if err := a.checker.Note(ctx, r.ConnID, r.Bucket, ref, info, keyID); err != nil {
		a.log.Warn("cannot update the catalog", "err", err)
	}
}
