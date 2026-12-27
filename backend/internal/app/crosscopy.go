package app

import (
	"context"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/relay"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// copyRequestAcross is copyRequest of a copy into another connection: the
// objects pass through this computer, so both sides must transfer files;
// neither needs a copy on the server.
func (a *App) copyRequestAcross(r objcopy.Request) error {
	for _, side := range []struct{ field, connID string }{
		{field: "connectionId", connID: r.ConnID},
		{field: "destConnectionId", connID: r.DestConnID},
	} {
		ok, err := a.conns.Available(side.connID, source.FeatureTransfers)
		if err != nil {
			return err
		}
		if !ok {
			return rpc.Problemf(side.field, objcopy.ProblemUnsupported,
				"the provider of the connection cannot transfer files")
		}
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
	_, err := objcopy.Check(r)
	return err
}

// checkCopyAcross is checkCopy into another connection. As there, a
// connection without buckets is not opened.
func (a *App) checkCopyAcross(ctx context.Context, r objcopy.Request) (check, error) {
	if !r.DestNoBuckets {
		dst, err := a.copySide(ctx, r.DestConnID)
		if err != nil {
			return check{}, err
		}
		if err := dst.CheckWrites(ctx, r.DestBucket); err != nil {
			return refusalCheck("destBucket", err)
		}
	}
	if r.Mode != objcopy.ModeMove || r.NoBuckets {
		return checkOf(nil)
	}
	src, err := a.copySide(ctx, r.ConnID)
	if err != nil {
		return check{}, err
	}
	return checkOf(objcopy.CheckMoveSource(ctx, crossSource{objectsCopy: src}, r))
}

func (a *App) startCopyAcross(ctx context.Context, r objcopy.Request) (objcopy.StartResult, error) {
	src, err := a.copySide(ctx, r.ConnID)
	if err != nil {
		return objcopy.StartResult{}, err
	}
	dst, err := a.copySide(ctx, r.DestConnID)
	if err != nil {
		return objcopy.StartResult{}, err
	}
	return a.copies.StartAcross(ctx, crossSource{objectsCopy: src},
		crossDest{objectsCopy: dst, from: src, temp: &a.copyTemp}, r)
}

// crossSource is the connection a copy into another one reads from. A move
// removes each copied source by what was copied (source.CopiedSourceRemover):
// unlike within a connection, a storage that renames does not move it.
type crossSource struct {
	objectsCopy
}

// crossDest is the connection a copy from another one writes into; its Copy
// reads the object from the other connection (from) through this computer.
type crossDest struct {
	objectsCopy

	from objectsCopy
	temp *relay.Dir
}

var (
	_ objcopy.Storage           = crossSource{}
	_ objcopy.MoveSourceChecker = crossSource{}
	_ objcopy.FolderRemover     = crossSource{}
	_ objcopy.Storage           = crossDest{}
	_ objcopy.WriteChecker      = crossDest{}
	_ objcopy.ExclusiveChecker  = crossDest{}
	_ objcopy.FolderMaker       = crossDest{}
	_ source.KeyValidator       = crossDest{}
)

func (s crossSource) CheckMoveSource(ctx context.Context, bucket string) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	if _, ok := objs.(source.CopiedSourceRemover); !ok {
		return rpc.Problemf("mode", source.ProblemMoveUnsupported,
			"the storage cannot safely remove copied sources")
	}
	if c, ok := objs.(interface{ CheckMoveSource(context.Context) error }); ok {
		return c.CheckMoveSource(ctx)
	}
	return nil
}

func (s crossSource) RemoveEmptyFolders(ctx context.Context, bucket string, prefixes []string) error {
	objs, err := s.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	if mv, ok := objs.(source.Mover); ok {
		return mv.RemoveEmptyFolders(ctx, prefixes)
	}
	return nil
}

// Copy reads src with the key copyWithKeys would read it with and writes
// it with the key of the destination bucket, or without a key: a key of
// another connection is not carried over.
func (d crossDest) Copy(
	ctx context.Context, src, dst source.BucketObject, options objcopy.CopyOptions,
) (source.Copied, error) {
	srcObjs, err := d.from.open(ctx, src.Bucket)
	if err != nil {
		return source.Copied{}, fsops.DataError(err)
	}
	defer srcObjs.Close()
	dstObjs, err := d.open(ctx, dst.Bucket)
	if err != nil {
		return source.Copied{}, fsops.DataError(err)
	}
	defer dstObjs.Close()
	wo := source.WriteOptions{IfAbsent: options.IfAbsent}
	var writeKeyID string
	if d.customerKeys {
		key, keyID, release, err := d.a.writeAccess(ctx, d.connID, dst.Bucket, "")
		if err != nil {
			return source.Copied{}, err
		}
		defer release()
		wo.CustomerKey, writeKeyID = key, keyID
	}
	var copied source.Copied
	read := func(key *source.CustomerKey, _ string) error {
		c, err := d.temp.Copy(ctx, srcObjs, src.Ref, source.ReadOptions{CustomerKey: key},
			dstObjs, dst.Ref.Key, wo)
		copied = c
		return err
	}
	if d.from.customerKeys {
		err = d.a.readWithKey(ctx, d.from.connID, src, read)
	} else {
		err = read(nil, "")
	}
	if err != nil {
		return source.Copied{}, fsops.DataError(err)
	}
	if d.customerKeys {
		b := bucketRef{ConnID: d.connID, Bucket: dst.Bucket}
		d.a.noteWritten(ctx, b, catalog.Ref{Key: dst.Ref.Key, VersionID: copied.VersionID}, copied.ETag,
			writeKeyID, copied.WithoutKey)
	}
	return copied, nil
}

// CheckIfAbsent asks whether an upload can be published only where the key
// is absent; the storage asks again by size for each object.
func (d crossDest) CheckIfAbsent(ctx context.Context, bucket string, _ objcopy.Mode) error {
	objs, err := d.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	checker, ok := objs.(source.ExclusiveWriteChecker)
	if !ok {
		return rpc.Errorf(rpc.KindNotImplemented, "the storage cannot guard an existing copy destination")
	}
	return checker.CheckUploadIfAbsent(ctx, -1)
}

func (d crossDest) CreateFolder(ctx context.Context, bucket, prefix string) error {
	objs, err := d.open(ctx, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	_, _, err = objs.CreateFolder(ctx, prefix, source.WriteOptions{})
	return err
}
