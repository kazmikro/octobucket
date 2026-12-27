package app

import (
	"context"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

type bucketCreateParams struct {
	ConnID     string `json:"connectionId"`
	Name       string `json:"name"`
	ObjectLock bool   `json:"objectLock"`
}

func (p *bucketCreateParams) Validate() error { return required("connectionId", p.ConnID) }

type bucketNameParams struct {
	ConnID string `json:"connectionId"`
	Name   string `json:"name"`
}

func (p *bucketNameParams) Validate() error { return required("connectionId", p.ConnID) }

type bucketDeleteParams struct {
	ConnID string `json:"connectionId"`
	Name   string `json:"name"`
	// Force empties the bucket (all versions) first.
	Force bool   `json:"force"`
	OpID  string `json:"opId,omitempty"`
}

func (p bucketDeleteParams) Validate() error {
	return firstErr(required("connectionId", p.ConnID), required("name", p.Name))
}

var (
	_ rpc.Validator = (*bucketCreateParams)(nil)
	_ rpc.Validator = (*bucketDeleteParams)(nil)
	_ rpc.Validator = (*bucketNameParams)(nil)
)

func (a *App) registerBuckets() {
	s := a.srv

	s.Handle("bucket.list", rpc.Typed(a.listBuckets))
	s.Handle("bucket.checkName", rpc.Typed(a.checkBucketName))
	s.Handle("bucket.create", rpc.Typed(a.createBucket))
	s.Handle("bucket.delete", a.counted(opDelete, rpc.Typed(a.deleteBucket)))
}

func (a *App) listBuckets(ctx context.Context, p connParams) (items[source.Bucket], error) {
	b, err := a.storage.Buckets(ctx, p.ConnID)
	if err != nil {
		return items[source.Bucket]{}, err
	}
	list, err := b.List(ctx)
	return newItems(list), err
}

// checkBucketName applies the provider's naming rules; no request is made.
func (a *App) checkBucketName(ctx context.Context, p bucketNameParams) (check, error) {
	b, err := a.storage.Buckets(ctx, p.ConnID)
	if err != nil {
		return check{}, err
	}
	return checkOf(b.CheckName(p.Name))
}

func (a *App) createBucket(ctx context.Context, p bucketCreateParams) (source.Bucket, error) {
	b, err := a.storage.Buckets(ctx, p.ConnID)
	if err != nil {
		return source.Bucket{}, err
	}
	created, err := b.Create(ctx, source.NewBucket{Name: p.Name, ObjectLock: p.ObjectLock})
	if err == nil {
		a.bucketsChanged(ctx, p.ConnID)
	}
	return created, err
}

// BucketsChangedMethod is the notification that a further client (an agent)
// created or deleted a bucket: the main one knows of its own.
const BucketsChangedMethod = "buckets.changed"

type bucketsChanged struct {
	ConnID string `json:"connectionId"`
}

func (a *App) bucketsChanged(ctx context.Context, connID string) {
	if rpc.FromFurtherClient(ctx) {
		_ = a.srv.Notify(BucketsChangedMethod, bucketsChanged{ConnID: connID})
	}
}

func (a *App) deleteBucket(ctx context.Context, p bucketDeleteParams) (rpc.Empty, error) {
	b, err := a.storage.Buckets(ctx, p.ConnID)
	if err != nil {
		return rpc.Empty{}, err
	}
	prog := a.progressNotifier(p.OpID)
	o := source.DeleteBucketOptions{Force: p.Force, Progress: func(done int) {
		if prog != nil {
			prog(done, -1)
		}
	}}
	if err := b.Delete(ctx, p.Name, o); err != nil {
		return rpc.Empty{}, err
	}
	a.bucketsChanged(ctx, p.ConnID)
	return rpc.Empty{}, nil
}
