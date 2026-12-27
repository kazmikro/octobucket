// Package storage opens the data of saved connections for the core: the
// buckets and their objects where the kind has buckets, the files as objects
// where it has paths. It chooses by the addressing of the provider and the
// interfaces of its kind's runtime, never by the kind itself.
package storage

import (
	"bytes"
	"context"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Connections is what the Opener reads of the saved connections;
// conn.Manager implements it.
type Connections interface {
	Get(connID string) (conn.Connection, error)
	// Target reads the secrets of the connection from the keyring.
	Target(ctx context.Context, connID string) (source.Target, error)
}

var _ Connections = (*conn.Manager)(nil)

// Opener opens the data access of a saved connection by what the runtime of
// its kind implements.
type Opener struct {
	conns Connections
	reg   *source.Registry
}

func NewOpener(conns Connections, reg *source.Registry) *Opener {
	return &Opener{conns: conns, reg: reg}
}

// Buckets opens the buckets of a connection addressed by buckets; any other
// connection, one of an unknown provider included, is refused: it lacks
// buckets (FeatureUnsupportedError).
func (o *Opener) Buckets(ctx context.Context, connID string) (source.Buckets, error) {
	b, _, err := o.buckets(ctx, connID, source.FeatureBuckets)
	return b, err
}

// Versioned is the objects of a bucket that keeps versions.
type Versioned interface {
	source.Objects
	source.Versions
}

// Versions opens the objects of a bucket as Buckets and Buckets.Objects do;
// a connection without buckets and a bucket that keeps no versions are
// refused as lacking versioning. The caller closes what it got.
func (o *Opener) Versions(ctx context.Context, connID, bucket string) (Versioned, error) {
	b, connName, err := o.buckets(ctx, connID, source.FeatureVersioning)
	if err != nil {
		return nil, err
	}
	objs, err := b.Objects(ctx, bucket)
	if err != nil {
		return nil, err
	}
	v, ok := objs.(Versioned)
	if !ok {
		_ = objs.Close()
		return nil, FeatureUnsupportedError(connName, source.FeatureVersioning)
	}
	return v, nil
}

// buckets opens the buckets of a connection addressed by buckets and
// refuses any other as lacking feature, the one the caller needs.
func (o *Opener) buckets(ctx context.Context, connID string, feature source.FeatureID) (source.Buckets, string, error) {
	c, err := o.conns.Get(connID)
	if err != nil {
		return nil, "", err
	}
	p, ok := o.reg.Provider(c.Provider)
	if !ok {
		return nil, "", FeatureUnsupportedError(c.Name, feature)
	}
	rt, addressing := o.runtime(p)
	br, ok := rt.(source.BucketsRuntime)
	if addressing != source.AddressingBuckets || !ok {
		return nil, "", FeatureUnsupportedError(c.Name, feature)
	}
	b, err := br.Buckets(ctx, connID)
	return b, c.Name, err
}

// Objects opens the objects of a bucket of a connection addressed by
// buckets, or the files of a connection addressed by paths (bucket ""),
// which it opens once now: it reads the keyring once, and the caller closes
// what it got. In that order it refuses a connection with paths given a
// bucket (after opening it), a missing bucket, and a connection that has
// neither.
func (o *Opener) Objects(ctx context.Context, connID, bucket string) (source.Objects, error) {
	c, err := o.conns.Get(connID)
	if err != nil {
		return nil, err
	}
	p, ok := o.reg.Provider(c.Provider)
	if !ok {
		return nil, rpc.Errorf(rpc.KindNotFound, "unknown provider %q", c.Provider)
	}
	rt, addressing := o.runtime(p)
	if fr, ok := rt.(source.FilesRuntime); ok && addressing == source.AddressingPaths {
		f, err := o.openFiles(ctx, connID, fr)
		if err != nil {
			return nil, fsops.RPCError(err)
		}
		if bucket != "" {
			_ = f.Close()
			return nil, rpc.InvalidParamsf("the connection has no buckets")
		}
		return fsops.ObjectsOn(f), nil
	}
	return o.bucketObjects(ctx, connID, c.Name, rt, addressing, bucket)
}

// bucketObjects opens a bucket of a connection that is not addressed by
// paths; in that order it refuses a missing bucket and a connection without
// buckets.
func (o *Opener) bucketObjects(
	ctx context.Context, connID, connName string, rt source.Runtime, addressing source.Addressing, bucket string,
) (source.Objects, error) {
	if bucket == "" {
		return nil, rpc.InvalidParamsf("bucket is required")
	}
	br, ok := rt.(source.BucketsRuntime)
	if addressing != source.AddressingBuckets || !ok {
		return nil, FeatureUnsupportedError(connName, source.FeatureBuckets)
	}
	b, err := br.Buckets(ctx, connID)
	if err != nil {
		return nil, err
	}
	return b.Objects(ctx, bucket)
}

// PerCall checks a connection the way Objects does before it opens a bucket
// (a connection with paths is opened once and closed) and returns it for
// work that outlives the request and runs in parallel (transfers, copies):
// see PerCall.Objects.
func (o *Opener) PerCall(ctx context.Context, connID string) (PerCall, error) {
	c, err := o.conns.Get(connID)
	if err != nil {
		return PerCall{}, err
	}
	p, ok := o.reg.Provider(c.Provider)
	if !ok {
		return PerCall{}, rpc.Errorf(rpc.KindNotFound, "unknown provider %q", c.Provider)
	}
	rt, addressing := o.runtime(p)
	pc := PerCall{o: o, connID: connID, connName: c.Name, addressing: addressing, provider: c.Provider, settings: c.Settings}
	if addressing == source.AddressingNone {
		return pc, nil
	}
	t, err := o.conns.Target(ctx, connID)
	if err != nil {
		return PerCall{}, err
	}
	if t.Provider.ID() != c.Provider || !bytes.Equal(t.Settings, c.Settings) {
		return PerCall{}, rpc.Errorf(rpc.KindConflict, "connection changed while opening it")
	}
	switch addressing {
	case source.AddressingBuckets:
		pc.buckets, err = rt.(source.BucketsRuntime).TargetBuckets(ctx, t)
		if err != nil {
			return PerCall{}, err
		}
	case source.AddressingPaths:
		fr := rt.(source.FilesRuntime)
		pc.openFiles = func(ctx context.Context) (source.Files, error) { return fr.Files(ctx, t) }
		f, err := pc.openFiles(ctx)
		if err != nil {
			return PerCall{}, fsops.RPCError(err)
		}
		if err := f.Close(); err != nil {
			return PerCall{}, fsops.RPCError(err)
		}
	}
	return pc, nil
}

// PerCall is a connection checked by Opener.PerCall.
type PerCall struct {
	o          *Opener
	connID     string
	connName   string
	addressing source.Addressing
	provider   string
	settings   []byte
	buckets    source.Buckets
	openFiles  func(ctx context.Context) (source.Files, error)
}

func (p PerCall) Addressing() source.Addressing { return p.addressing }

// Objects is the storage of a connection with paths (bucket ""), which opens
// the connection on every call and so takes concurrent calls that last, or
// the objects of a bucket as Opener.Objects opens them. It refuses what
// Opener.Objects refuses, apart from what PerCall has checked.
func (p PerCall) Objects(ctx context.Context, bucket string) (source.Objects, error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	if p.openFiles == nil {
		if bucket == "" {
			return nil, rpc.InvalidParamsf("bucket is required")
		}
		if p.buckets == nil {
			return nil, FeatureUnsupportedError(p.connName, source.FeatureBuckets)
		}
		return p.buckets.Objects(ctx, bucket)
	}
	if bucket != "" {
		return nil, rpc.InvalidParamsf("the connection has no buckets")
	}
	return fsops.NewObjects(func(ctx context.Context) (source.Files, error) {
		if err := p.check(); err != nil {
			return nil, err
		}
		return p.openFiles(ctx)
	}), nil
}

func (p PerCall) Buckets() (source.Buckets, error) {
	if p.buckets == nil {
		return nil, FeatureUnsupportedError(p.connName, source.FeatureBuckets)
	}
	return p.buckets, nil
}

func (p PerCall) check() error {
	c, err := p.o.conns.Get(p.connID)
	if err != nil {
		return err
	}
	if c.Provider != p.provider || !bytes.Equal(c.Settings, p.settings) {
		return rpc.Errorf(rpc.KindConflict, "connection settings changed after the operation was prepared")
	}
	return nil
}

func (o *Opener) runtime(p source.Provider) (source.Runtime, source.Addressing) {
	matrix, _ := o.reg.Matrix(p.ID())
	rt, _ := o.reg.Runtime(p.Kind())
	return rt, source.AddressingOf(matrix, rt)
}

func (o *Opener) openFiles(ctx context.Context, connID string, fr source.FilesRuntime) (source.Files, error) {
	t, err := o.conns.Target(ctx, connID)
	if err != nil {
		return nil, err
	}
	return fr.Files(ctx, t)
}
