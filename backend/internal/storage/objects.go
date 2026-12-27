package storage

import (
	"context"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// ListAll calls page with every object under prefix, a listing page at a
// time.
func ListAll(ctx context.Context, objs source.Objects, prefix string, page func([]source.Object) error) error {
	for token := ""; ; {
		p, err := objs.List(ctx, source.ListRequest{Prefix: prefix, Recursive: true, Token: token})
		if err != nil {
			return err
		}
		if err := page(p.Objects); err != nil {
			return err
		}
		if token = p.NextToken; token == "" {
			return nil
		}
	}
}

// Count sums the objects under prefix; on an error, what was counted so far.
func Count(ctx context.Context, objs source.Objects, prefix string) (source.Usage, error) {
	var u source.Usage
	err := ListAll(ctx, objs, prefix, func(page []source.Object) error {
		for _, o := range page {
			u.Objects++
			u.Bytes += o.Size
		}
		return nil
	})
	return u, err
}

// Exists tells whether key is taken, as the storage tells it (source.Exister)
// or else by a HEAD without a key: an object that needs a customer key to be
// read exists.
func Exists(ctx context.Context, objs source.Objects, key string) (bool, error) {
	if e, ok := objs.(source.Exister); ok {
		return e.Exists(ctx, key)
	}
	_, err := objs.Head(ctx, source.ObjectRef{Key: key}, source.ReadOptions{})
	if err == nil {
		return true, nil
	}
	switch rpc.AsError(err).Kind() {
	case rpc.KindNotFound:
		return false, nil
	case rpc.KindKeyRequired:
		return true, nil
	}
	return false, err
}
