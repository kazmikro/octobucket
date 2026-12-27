package app

import (
	"context"
	"time"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

type copyParams struct {
	bucketRef

	// Prefix is the folder the selection is in; an object keeps its path
	// relative to it.
	Prefix     string       `json:"prefix"`
	Keys       []string     `json:"keys"`
	Prefixes   []string     `json:"prefixes"`
	DestConnID string       `json:"destConnectionId,omitempty"`
	DestBucket string       `json:"destBucket"`
	DestPrefix string       `json:"destPrefix"`
	DestTyped  bool         `json:"destTyped,omitempty"`
	Mode       objcopy.Mode `json:"mode"`
}

func (p copyParams) request() objcopy.Request {
	return objcopy.Request{
		ConnID: p.ConnID, Bucket: p.Bucket, Prefix: p.Prefix, Keys: p.Keys, Prefixes: p.Prefixes,
		DestConnID: p.DestConnID, DestBucket: p.DestBucket, DestPrefix: p.DestPrefix,
		DestTyped: p.DestTyped, Mode: p.Mode,
	}
}

// Validate leaves the buckets to objcopy.Check: storages without buckets
// have none.
func (p copyParams) Validate() error { return required("connectionId", p.ConnID) }

type copyStartParams struct {
	copyParams

	OnConflict string `json:"onConflict,omitempty"`
}

var (
	_ rpc.Validator = (*copyParams)(nil)
	_ rpc.Validator = (*copyStartParams)(nil)
)

func (a *App) registerCopies() {
	s := a.srv

	s.Handle("copy.check", rpc.Typed(a.checkCopy))
	s.Handle("copy.start", rpc.Typed(a.startCopy))
	s.Handle("copy.cancel", rpc.Typed(a.cancelCopy))
	s.Handle("copy.list", rpc.Typed(a.listCopies))
}

// checkCopy checks a copy as copy.start does before it lists the
// selection: also whether the destination bucket takes writes now (one
// request at most a minute) and, for a move, whether the source bucket lets
// a move remove what it copied. A storage without buckets is not opened, as
// that takes a login.
func (a *App) checkCopy(ctx context.Context, p copyParams) (check, error) {
	r, err := a.withBuckets(p.request())
	if err != nil {
		return check{}, err
	}
	if err := a.copyRequest(r); err != nil {
		return checkOf(err)
	}
	if r.Across() {
		return a.checkCopyAcross(ctx, r)
	}
	if r.NoBuckets {
		return checkOf(nil)
	}
	st, err := a.copyStorage(ctx, p.ConnID)
	if err != nil {
		return check{}, err
	}
	if c, ok := st.(objcopy.WriteChecker); ok {
		if err := c.CheckWrites(ctx, r.DestBucket); err != nil {
			return refusalCheck("destBucket", err)
		}
	}
	return checkOf(objcopy.CheckMoveSource(ctx, st, r))
}

// withBuckets tells a request whether the storages have buckets.
func (a *App) withBuckets(r objcopy.Request) (objcopy.Request, error) {
	buckets, err := a.conns.Available(r.ConnID, source.FeatureBuckets)
	if err != nil {
		return r, err
	}
	r.NoBuckets = !buckets
	if !r.Across() {
		return r, nil
	}
	buckets, err = a.conns.Available(r.DestConnID, source.FeatureBuckets)
	r.DestNoBuckets = !buckets
	return r, err
}

func (a *App) copyRequest(r objcopy.Request) error {
	if r.Across() {
		return a.copyRequestAcross(r)
	}
	ok, err := a.conns.Available(r.ConnID, source.FeatureServerCopy)
	if err != nil {
		return err
	}
	if !ok {
		return rpc.Problemf("connectionId", objcopy.ProblemUnsupported,
			"the provider of the connection cannot copy objects")
	}
	if r.Mode == objcopy.ModeMove {
		ok, err := a.conns.Available(r.ConnID, source.FeatureMove)
		if err != nil {
			return err
		}
		if !ok {
			return rpc.Problemf("mode", source.ProblemMoveUnsupported,
				"the provider of the connection cannot move objects safely")
		}
	}
	_, err = objcopy.Check(r)
	return err
}

func (a *App) startCopy(ctx context.Context, p copyStartParams) (objcopy.StartResult, error) {
	r, err := a.withBuckets(p.request())
	if err != nil {
		return objcopy.StartResult{}, err
	}
	r.OnConflict = p.OnConflict
	if err := a.copyRequest(r); err != nil {
		return objcopy.StartResult{}, err
	}
	if r.Across() {
		return a.startCopyAcross(ctx, r)
	}
	st, err := a.copyStorage(ctx, p.ConnID)
	if err != nil {
		return objcopy.StartResult{}, err
	}
	return a.copies.Start(ctx, st, r)
}

// copyStorage opens the connection of a copy: a connection with paths is
// opened once now and then on every call of the copy, whose objects are
// copied several at a time; the buckets of a connection with buckets are
// opened now, each bucket on every call.
func (a *App) copyStorage(ctx context.Context, connID string) (objcopy.Storage, error) {
	s, err := a.copySide(ctx, connID)
	if err != nil {
		return nil, err
	}
	return s.storage(), nil
}

// copySide is the connection of one side of a copy, as copyStorage opens it.
func (a *App) copySide(ctx context.Context, connID string) (objectsCopy, error) {
	pc, err := a.storage.PerCall(ctx, connID)
	if err != nil {
		return objectsCopy{}, err
	}
	keys, err := a.customerKeys(connID)
	if err != nil {
		return objectsCopy{}, err
	}
	if pc.Addressing() == source.AddressingPaths {
		files, err := pc.Objects(ctx, "")
		if err != nil {
			return objectsCopy{}, err
		}
		open := func(ctx context.Context, _ string) (source.Objects, error) { return pc.Objects(ctx, "") }
		return newObjectsCopy(a, connID, keys, nil, files, open), nil
	}
	b, err := pc.Buckets()
	if err != nil {
		return objectsCopy{}, err
	}
	return newObjectsCopy(a, connID, keys, b, b, pc.Objects), nil
}

func (a *App) cancelCopy(_ context.Context, p idParams) (rpc.Empty, error) {
	return rpc.Empty{}, a.copies.Cancel(p.ID)
}

func (a *App) listCopies(context.Context, rpc.Empty) (items[objcopy.Copy], error) {
	return newItems(a.copies.List()), nil
}

// objectsCopy is a connection as a copy sees it: its objects, and the
// buckets that hold them where it has buckets.
type objectsCopy struct {
	a      *App
	connID string
	// customerKeys: the copy chooses the keys it reads and writes with.
	customerKeys bool
	// buckets is nil for a connection without buckets.
	buckets source.Buckets
	// rules is what applies the storage's KeyValidator and DeleteGuard
	// without opening a bucket: the Buckets, or the Objects of a connection
	// without buckets.
	rules any
	open  func(ctx context.Context, bucket string) (source.Objects, error)
	// partThreshold is the size above which an object is copied in parts.
	partThreshold int64
}

// movingCopy is an objectsCopy whose objects move on the storage itself
// (source.Mover) instead of being copied and deleted.
type movingCopy struct {
	objectsCopy
}

var (
	_ objcopy.Storage      = objectsCopy{}
	_ objcopy.WriteChecker = objectsCopy{}
	_ source.KeyValidator  = objectsCopy{}
	_ source.DeleteGuard   = objectsCopy{}
	_ objcopy.Mover        = movingCopy{}
)

// newCopyStorage is a movingCopy where rules (the objects of a connection
// without buckets) is a source.Mover.
func newCopyStorage(
	a *App, connID string, customerKeys bool, buckets source.Buckets, rules any,
	open func(ctx context.Context, bucket string) (source.Objects, error),
) objcopy.Storage {
	return newObjectsCopy(a, connID, customerKeys, buckets, rules, open).storage()
}

func newObjectsCopy(
	a *App, connID string, customerKeys bool, buckets source.Buckets, rules any,
	open func(ctx context.Context, bucket string) (source.Objects, error),
) objectsCopy {
	return objectsCopy{a: a, connID: connID, customerKeys: customerKeys, buckets: buckets, rules: rules,
		open: open, partThreshold: a.copyLimit}
}

// storage is s as a copy within its connection sees it.
func (s objectsCopy) storage() objcopy.Storage {
	if _, ok := s.rules.(source.Mover); ok && s.buckets == nil {
		return movingCopy{objectsCopy: s}
	}
	return s
}

func (s objectsCopy) List(
	ctx context.Context, bucket, prefix string, page func([]objcopy.Object) error,
) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	each := func(p []source.Object) error {
		list := make([]objcopy.Object, 0, len(p))
		for _, o := range p {
			list = append(list, objcopy.Object{Key: o.Key, Size: o.Size})
		}
		return page(list)
	}
	return listTree(ctx, objs, prefix, each)
}

func (s objectsCopy) Exists(ctx context.Context, bucket, key string) (bool, error) {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return false, err
	}
	defer objs.Close()
	return storage.Exists(ctx, objs, key)
}

// Copy copies src to dst. Where the connection has customer keys it reads
// the object with the key remembered for it, else with the key of its
// bucket, without asking first whether it needs one (a HEAD per object).
// The copy is a new object of the destination bucket: it gets that bucket's
// key, or, without one, the key the source was read with. Errors keep the
// kinds of the errors of moving data, as copies always have.
func (s objectsCopy) Copy(ctx context.Context, src, dst source.BucketObject, options objcopy.CopyOptions) (source.Copied, error) {
	copyWith, err := s.copier(ctx, src, dst)
	if err != nil {
		return source.Copied{}, fsops.DataError(err)
	}
	withPolicy := func(ctx context.Context, o source.CopyOptions) (source.Copied, error) {
		o.Write.IfAbsent = options.IfAbsent
		o.ForMove = options.Move
		return copyWith(ctx, o)
	}
	if !s.customerKeys {
		copied, err := withPolicy(ctx, source.CopyOptions{PartThreshold: s.partThreshold})
		return copied, fsops.DataError(err)
	}
	copied, err := s.copyWithKeys(ctx, src, dst, withPolicy)
	return copied, fsops.DataError(err)
}

type copyFunc func(ctx context.Context, o source.CopyOptions) (source.Copied, error)

// copier is how src is copied to dst: between buckets on the server where
// the buckets can (source.BucketCopier), else within the objects of one
// bucket or of a connection without buckets (source.ObjectCopier). The
// buckets of both are opened first.
func (s objectsCopy) copier(ctx context.Context, src, dst source.BucketObject) (copyFunc, error) {
	srcObjs, err := s.open(ctx, src.Bucket)
	if err != nil {
		return nil, err
	}
	defer srcObjs.Close()
	dstObjs, err := s.open(ctx, dst.Bucket)
	if err != nil {
		return nil, err
	}
	_ = dstObjs.Close()
	if bc, ok := s.buckets.(source.BucketCopier); ok {
		return func(ctx context.Context, o source.CopyOptions) (source.Copied, error) {
			return bc.Copy(ctx, src, dst, o)
		}, nil
	}
	if _, ok := srcObjs.(source.ObjectCopier); !ok || src.Bucket != dst.Bucket {
		return nil, rpc.Errorf(rpc.KindNotImplemented, "the storage of the connection cannot copy objects")
	}
	return func(ctx context.Context, o source.CopyOptions) (source.Copied, error) {
		objs, err := s.open(ctx, src.Bucket)
		if err != nil {
			return source.Copied{}, err
		}
		defer objs.Close()
		return objs.(source.ObjectCopier).Copy(ctx, src.Ref, dst.Ref.Key, o)
	}, nil
}

func (s objectsCopy) copyWithKeys(
	ctx context.Context, src, dst source.BucketObject, copyWith copyFunc,
) (source.Copied, error) {
	a := s.a
	writeKey, writeKeyID, release, err := a.writeAccess(ctx, s.connID, dst.Bucket, "")
	if err != nil {
		return source.Copied{}, err
	}
	defer release()
	var copied source.Copied
	err = a.readWithKey(ctx, s.connID, src, func(readKey *source.CustomerKey, readKeyID string) error {
		// The read key is the key of the copy where the bucket has none.
		key, keyID := writeKey, writeKeyID
		if keyID == "" {
			key, keyID = readKey, readKeyID
		}
		c, err := copyWith(ctx, source.CopyOptions{
			Read: source.ReadOptions{CustomerKey: readKey}, Write: source.WriteOptions{CustomerKey: key},
			PartThreshold: s.partThreshold,
		})
		if err != nil {
			return err
		}
		copied = c
		b := bucketRef{ConnID: s.connID, Bucket: dst.Bucket}
		a.noteWritten(ctx, b, catalog.Ref{Key: dst.Ref.Key, VersionID: c.VersionID}, c.ETag, keyID, c.WithoutKey)
		return nil
	})
	return copied, err
}

// readWithKey calls read with the customer key src is read with: the key
// remembered for it, else the key of its bucket, without asking first
// whether it needs one (a HEAD per object). The key is held until read
// returns, so what read records with it stays valid.
func (a *App) readWithKey(
	ctx context.Context, connID string, src source.BucketObject,
	read func(key *source.CustomerKey, keyID string) error,
) error {
	keyID := a.rememberedKey(ctx, connID, src.Bucket, src.Ref)
	byDefault := keyID == ""
	if byDefault {
		keyID = a.keys.DefaultFor(connID, src.Bucket).KeyID
	}
	try := func(keyID string) error {
		var key *source.CustomerKey
		if keyID != "" {
			k, release, err := a.keyAccess(ctx, keyID)
			if err != nil {
				return err
			}
			defer release()
			key = k
		}
		return read(key, keyID)
	}
	err := try(keyID)
	if err != nil && byDefault && keyID != "" && rpc.AsError(err).Kind() == rpc.KindKeyMismatch {
		// A bucket's default key is no proof that every object in it is
		// encrypted: a plain object refuses it as well.
		plainErr := try("")
		if plainErr == nil || rpc.AsError(plainErr).Kind() != rpc.KindKeyRequired {
			err = plainErr
		}
	}
	return err
}

func (s objectsCopy) DeleteCopied(ctx context.Context, bucket string, info source.ObjectInfo) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return fsops.DataError(err)
	}
	defer objs.Close()
	d, ok := objs.(source.CopiedSourceRemover)
	if !ok {
		return rpc.Errorf(rpc.KindNotImplemented, "copy completed; the provider cannot safely remove this source")
	}
	return fsops.DataError(d.DeleteCopied(ctx, info))
}

func (s objectsCopy) ValidateKey(key string) error {
	if v, ok := s.rules.(source.KeyValidator); ok {
		return v.ValidateKey(key)
	}
	return nil
}

func (s objectsCopy) DeleteBlocked(info source.ObjectInfo, now time.Time) error {
	if g, ok := s.rules.(source.DeleteGuard); ok {
		return g.DeleteBlocked(info, now)
	}
	return nil
}

func (s movingCopy) Move(ctx context.Context, bucket, src, _, dst string, ifAbsent bool) (int64, error) {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return 0, err
	}
	defer objs.Close()
	return objs.(source.Mover).Move(ctx, src, dst, ifAbsent)
}

func (s movingCopy) RemoveEmptyFolders(ctx context.Context, bucket string, prefixes []string) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	return objs.(source.Mover).RemoveEmptyFolders(ctx, prefixes)
}

func (s movingCopy) CreateFolder(ctx context.Context, bucket, prefix string) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	_, _, err = objs.CreateFolder(ctx, prefix, source.WriteOptions{})
	return err
}

func (s objectsCopy) CheckIfAbsent(ctx context.Context, bucket string, mode objcopy.Mode) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	checker, ok := objs.(interface {
		CheckCopyIfAbsent(context.Context, int64) error
	})
	if !ok {
		return rpc.Errorf(rpc.KindNotImplemented, "the storage cannot guard an existing copy destination")
	}
	return checker.CheckCopyIfAbsent(ctx, -1)
}

func (s movingCopy) CheckIfAbsent(ctx context.Context, bucket string, mode objcopy.Mode) error {
	if mode != objcopy.ModeMove {
		return s.objectsCopy.CheckIfAbsent(ctx, bucket, mode)
	}
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	checker, ok := objs.(interface{ CheckMoveIfAbsent(context.Context) error })
	if !ok {
		return rpc.Errorf(rpc.KindNotImplemented, "the storage cannot guard an existing move destination")
	}
	return checker.CheckMoveIfAbsent(ctx)
}

func (s objectsCopy) CheckWrites(ctx context.Context, bucket string) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	return source.CheckWrites(ctx, objs)
}

var _ objcopy.MoveSourceChecker = objectsCopy{}

// CheckMoveSource catches a provider or bucket that cannot conditionally
// remove sources before the client is asked to authorize replacement.
func (s objectsCopy) CheckMoveSource(ctx context.Context, bucket string) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	if _, ok := objs.(source.Mover); ok {
		return nil
	}
	if _, ok := objs.(source.CopiedSourceRemover); !ok {
		return rpc.Errorf(rpc.KindNotImplemented, "the storage cannot safely remove copied sources")
	}
	if c, ok := objs.(interface{ CheckMoveSource(context.Context) error }); ok {
		return c.CheckMoveSource(ctx)
	}
	return nil
}
