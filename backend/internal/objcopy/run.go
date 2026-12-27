package objcopy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// run copies the selected files in parallel, preserving explicit directory entries.
func (m *Manager) run(
	ctx context.Context, s sides, id string, r Request, items []item,
) error {
	var (
		wg   sync.WaitGroup
		next = make(chan item)
		mu   sync.Mutex

		last time.Time
	)
	progress := func() {
		mu.Lock()
		due := time.Since(last) >= m.progressInterval
		if due {
			last = time.Now()
		}
		mu.Unlock()
		if due {
			m.emit(id)
		}
	}
	var folders []item
	if s.realFolders(r) {
		mk, ok := s.dst.(FolderMaker)
		if !ok {
			return rpc.Errorf(rpc.KindNotImplemented, "the destination cannot make folders")
		}
		files := make([]item, 0, len(items))
		for _, it := range items {
			if !strings.HasSuffix(it.src, "/") {
				files = append(files, it)
				continue
			}
			if err := mk.CreateFolder(ctx, r.DestBucket, it.dst); err != nil {
				return err
			}
			folders = append(folders, it)
		}
		items = files
	}
	for range min(parallel, len(items)) {
		wg.Go(func() {
			for it := range next {
				m.copyOne(ctx, s, id, r, it)
				progress()
			}
		})
	}
feed:
	for _, it := range items {
		select {
		case next <- it:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	rm, ok := s.src.(FolderRemover)
	if ok && s.realFolders(r) && r.Mode == ModeMove && ctx.Err() == nil {
		// Only directories observed in the source and created in the destination
		// may be removed. A newly arrived empty subtree belongs to another writer.
		prefixes := make([]string, 0, len(folders))
		for _, it := range folders {
			prefixes = append(prefixes, it.src)
		}
		slices.Sort(prefixes)
		slices.Reverse(prefixes)
		if len(prefixes) > 0 {
			if err := rm.RemoveEmptyFolders(ctx, r.Bucket, prefixes); err != nil {
				m.fail(id, prefixes[0], err)
			}
		}
	}
	return ctx.Err()
}

// copyOne removes a move source only after successful publication.
func (m *Manager) copyOne(ctx context.Context, s sides, id string, r Request, it item) {
	if err := validateKey(s.dst, r, it.dst); err != nil {
		m.fail(id, it.src, err)
		return
	}
	if m.copyDelay > 0 {
		t := time.NewTimer(m.copyDelay)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
	ifAbsent := r.OnConflict != string(conflict.Replace)
	failed := func(err error) {
		if ctx.Err() != nil {
			return
		}
		exists := errors.Is(err, source.ErrExists)
		if r.OnConflict == string(conflict.Skip) && !exists && rpc.AsError(err).Kind() == rpc.KindConflict {
			exists, _ = s.dst.Exists(ctx, r.DestBucket, it.dst)
		}
		if r.OnConflict == string(conflict.Skip) && exists {
			m.update(id, func(c *Copy) { c.Skipped++; c.Total-- })
		} else {
			m.fail(id, it.src, err)
		}
	}
	if mv, ok := s.mover(); ok && r.Mode == ModeMove {
		size, err := mv.Move(ctx, r.Bucket, it.src, r.DestBucket, it.dst, ifAbsent)
		if err != nil {
			failed(err)
			return
		}
		m.update(id, func(c *Copy) {
			c.Copied++
			c.Deleted++
			c.Bytes += size
		})
		return
	}
	src := source.BucketObject{Bucket: r.Bucket, Ref: source.ObjectRef{Key: it.src}}
	dst := source.BucketObject{Bucket: r.DestBucket, Ref: source.ObjectRef{Key: it.dst}}
	copied, err := s.dst.Copy(ctx, src, dst, CopyOptions{IfAbsent: ifAbsent, Move: r.Mode == ModeMove})
	if err != nil {
		failed(err)
		return
	}
	m.update(id, func(c *Copy) {
		c.Copied++
		c.Bytes += copied.Source.Size
	})
	if r.Mode != ModeMove {
		return
	}
	if copied.Source.Key != it.src {
		m.fail(id, it.src, rpc.Errorf(rpc.KindProtocol, "the provider confirmed a different copy source"))
		return
	}
	// Deleting a key under retention would only hide it behind a delete
	// marker: the move would look done while the object stays.
	if g, ok := s.src.(source.DeleteGuard); ok {
		if err := g.DeleteBlocked(copied.Source, time.Now()); err != nil {
			m.fail(id, it.src, err)
			return
		}
	}
	if ctx.Err() != nil {
		m.update(id, func(c *Copy) { c.Kept++ })
		return
	}
	// A delete cut off by a cancel may or may not have happened on the
	// server; letting it finish keeps the reported outcome certain.
	if err := s.src.DeleteCopied(context.WithoutCancel(ctx), r.Bucket, copied.Source); err != nil {
		m.fail(id, it.src, err)
		return
	}
	m.update(id, func(c *Copy) { c.Deleted++ })
}

func validateKey(st Storage, r Request, key string) error {
	if key == "" {
		return rpc.InvalidParamsf("key must not be empty")
	}
	if r.Across() && r.DestNoBuckets && !r.NoBuckets {
		clean, err := source.CleanPath(key)
		if err != nil || clean != strings.TrimSuffix(key, "/") {
			return rpc.Problemf("key", ProblemKeyNotPath, "%q is not a file path as it stands", key)
		}
	}
	if v, ok := st.(source.KeyValidator); ok {
		return v.ValidateKey(key)
	}
	return nil
}

func (m *Manager) fail(id, key string, err error) {
	e := rpc.AsError(err)
	f := Failure{Key: key, Kind: e.Kind(), Message: e.Message}
	if e.Data != nil {
		f.Detail = e.Data.Detail
	}
	m.failWith(id, f)
}

func (m *Manager) failWith(id string, f Failure) {
	m.update(id, func(c *Copy) {
		c.Failed++
		if len(c.Errors) < MaxReportedErrors {
			c.Errors = append(c.Errors, f)
		} else {
			c.ErrorsTruncated = true
		}
	})
}
