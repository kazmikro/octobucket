package objcopy

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
)

// fakeStorage keeps buckets as maps of key → size.
type fakeStorage struct {
	mu      sync.Mutex
	buckets map[string]map[string]int64
	// failing keys cannot be copied; locked ones are under retention.
	failing map[string]bool
	locked  map[string]bool
	// undeletable keys are refused by Delete with the failure; deleteErr
	// fails a whole Delete after the keys before it.
	undeletable map[string]source.DeleteFailure
	deleteErr   map[string]error
	// writes answers CheckWrites by bucket (nil: writes are allowed).
	writes map[string]error
	// block, if set, makes every copy wait for it or for its context.
	block   chan struct{}
	copies  []string // "src → dst"
	deletes [][]string
}

func newFakeStorage(buckets map[string][]string) *fakeStorage {
	f := &fakeStorage{
		buckets: make(map[string]map[string]int64),
		failing: make(map[string]bool), locked: make(map[string]bool),
		undeletable: make(map[string]source.DeleteFailure), deleteErr: make(map[string]error),
	}
	for b, keys := range buckets {
		f.buckets[b] = make(map[string]int64)
		for _, k := range keys {
			f.buckets[b][k] = int64(len(k))
		}
	}
	return f
}

func (f *fakeStorage) List(
	ctx context.Context, bucket, prefix string, page func([]Object) error,
) error {
	f.mu.Lock()
	var objs []Object
	for _, k := range slices.Sorted(maps.Keys(f.buckets[bucket])) {
		if strings.HasPrefix(k, prefix) {
			objs = append(objs, Object{Key: k, Size: f.buckets[bucket][k]})
		}
	}
	f.mu.Unlock()
	return page(objs)
}

func (f *fakeStorage) Exists(_ context.Context, bucket, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.buckets[bucket][key]
	return ok, nil
}

func (f *fakeStorage) CheckWrites(_ context.Context, bucket string) error {
	return f.writes[bucket]
}

var (
	_ WriteChecker        = (*fakeStorage)(nil)
	_ source.KeyValidator = (*fakeStorage)(nil)
	_ source.DeleteGuard  = (*fakeStorage)(nil)
)

// ValidateKey and DeleteBlocked apply the rules of S3, as the storages of
// the application do.
func (f *fakeStorage) ValidateKey(key string) error { return s3x.ValidateKey(key) }

func (f *fakeStorage) DeleteBlocked(info source.ObjectInfo, now time.Time) error {
	return s3x.LockError(info, now)
}

func (f *fakeStorage) Copy(
	ctx context.Context, src, dst source.BucketObject, opts CopyOptions,
) (source.Copied, error) {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return source.Copied{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	size, ok := f.buckets[src.Bucket][src.Ref.Key]
	switch {
	case !ok:
		return source.Copied{}, rpc.Errorf(rpc.KindNotFound, "no %s", src.Ref.Key)
	case f.failing[src.Ref.Key]:
		return source.Copied{}, rpc.Errorf(rpc.KindAccessDenied, "denied")
	}
	if _, exists := f.buckets[dst.Bucket][dst.Ref.Key]; exists && opts.IfAbsent {
		return source.Copied{}, source.ErrExists
	}
	f.copies = append(f.copies, src.Bucket+"/"+src.Ref.Key+" → "+dst.Bucket+"/"+dst.Ref.Key)
	if f.buckets[dst.Bucket] == nil {
		f.buckets[dst.Bucket] = make(map[string]int64)
	}
	f.buckets[dst.Bucket][dst.Ref.Key] = size
	info := source.ObjectInfo{Key: src.Ref.Key, Size: size}
	if f.locked[src.Ref.Key] {
		until := time.Now().Add(time.Hour)
		info.LockMode, info.RetainUntil = "GOVERNANCE", &until
	}
	return source.Copied{Source: info}, nil
}

func (f *fakeStorage) DeleteCopied(_ context.Context, bucket string, info source.ObjectInfo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := info.Key
	f.deletes = append(f.deletes, []string{k})
	if err := f.deleteErr[k]; err != nil {
		return err
	}
	if failure, ok := f.undeletable[k]; ok {
		kind := failure.Kind
		if kind == "" {
			kind = rpc.KindInternal
		}
		err := rpc.Errorf(kind, "refused %s", k)
		err.Data.Detail = failure.Code
		return err
	}
	delete(f.buckets[bucket], k)
	return nil
}

func (f *fakeStorage) keys(bucket string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.buckets[bucket]))
}

// bareStorage is fakeStorage without the optional interfaces.
type bareStorage struct{ f *fakeStorage }

func (b bareStorage) List(ctx context.Context, bucket, prefix string, page func([]Object) error) error {
	return b.f.List(ctx, bucket, prefix, page)
}

func (b bareStorage) Exists(ctx context.Context, bucket, key string) (bool, error) {
	return b.f.Exists(ctx, bucket, key)
}

func (b bareStorage) Copy(ctx context.Context, src, dst source.BucketObject, opts CopyOptions) (source.Copied, error) {
	return b.f.Copy(ctx, src, dst, opts)
}

func (b bareStorage) DeleteCopied(ctx context.Context, bucket string, info source.ObjectInfo) error {
	return b.f.DeleteCopied(ctx, bucket, info)
}
