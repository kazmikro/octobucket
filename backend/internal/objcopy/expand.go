package objcopy

import (
	"context"
	"strings"
	"sync"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// expand lists the selection: the keys as they are, the prefixes with
// everything under them.
func expand(ctx context.Context, st Storage, r Request) ([]item, error) {
	dest := func(key string) string { return r.DestPrefix + strings.TrimPrefix(key, r.Prefix) }
	items := make([]item, 0, len(r.Keys))
	seen := make(map[string]bool)
	add := func(k string) {
		if !seen[k] {
			items = append(items, item{src: k, dst: dest(k)})
			seen[k] = true
		}
	}
	for _, k := range r.Keys {
		add(k)
	}
	for _, p := range r.Prefixes {
		err := st.List(ctx, r.Bucket, p, func(page []Object) error {
			for _, o := range page {
				if !strings.HasPrefix(o.Key, p) {
					return rpc.Errorf(rpc.KindProtocol, "the storage returned an object outside the selected folder")
				}
				if r.NoBuckets {
					clean, err := source.CleanPath(o.Key)
					if err != nil || clean != strings.TrimSuffix(o.Key, "/") {
						return rpc.Errorf(rpc.KindProtocol, "the storage returned an invalid file path")
					}
				}
				add(o.Key)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if r.Across() || r.DestBucket != r.Bucket {
		return items, nil
	}
	// Moving "a/a/x" and "a/x" from "a/" to "" would copy one onto the
	// other, and the order of the copies would decide what is kept.
	sources := make(map[string]bool, len(items))
	for _, it := range items {
		sources[it.src] = true
	}
	for _, it := range items {
		if sources[it.dst] {
			return nil, rpc.Problemf("destPrefix", ProblemOverlap,
				"%s would be copied onto %s, which is copied as well", it.src, it.dst)
		}
	}
	return items, nil
}

// existingKeys returns the destination keys of items that exist. A failed lookup is not proof of absence.
func existingKeys(
	ctx context.Context, st Storage, r Request, items []item,
) (map[string]bool, error) {
	wanted := make(map[string]bool, len(items))
	for _, it := range items {
		wanted[it.dst] = true
	}
	existing := make(map[string]bool)
	for _, p := range r.Prefixes {
		dir := r.DestPrefix + strings.TrimPrefix(p, r.Prefix)
		err := st.List(ctx, r.DestBucket, dir, func(page []Object) error {
			for _, o := range page {
				if wanted[o.Key] {
					existing[o.Key] = true
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
		next     = make(chan string)
	)
	for range min(parallel, len(r.Keys)) {
		wg.Go(func() {
			for key := range next {
				ok, err := st.Exists(ctx, r.DestBucket, key)
				mu.Lock()
				if err != nil && firstErr == nil {
					firstErr = err
				}
				if ok {
					existing[key] = true
				}
				mu.Unlock()
			}
		})
	}
	for _, k := range r.Keys {
		next <- r.DestPrefix + strings.TrimPrefix(k, r.Prefix)
	}
	close(next)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return existing, nil
}
