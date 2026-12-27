package app

import (
	"context"
	"strings"

	"octobucket/backend/internal/encryption"
	"octobucket/backend/internal/jobs"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/source"
)

// jobStore is what jobs read of the buckets of their sides, through the
// objects of the bucket.
type jobStore struct {
	objects    func(ctx context.Context, connID, bucket string) (source.Objects, error)
	needingKey func(
		ctx context.Context, connID, bucket, prefix string, recheck, examples int,
	) (encryption.NeedingKey, error)
}

var _ jobs.Store = jobStore{}

// sampleScan caps the objects listed to find a sample that passes a job's
// filters.
const sampleScan = 1000

func (s jobStore) Sample(
	ctx context.Context, connID, bucket, prefix string, n int, match rclone.MatchFunc,
) ([]string, error) {
	objs, err := s.objects(ctx, connID, bucket)
	if err != nil {
		return nil, err
	}
	defer objs.Close()
	r := source.ListRequest{Prefix: prefix, Recursive: true, PageSize: n}
	if match != nil {
		r.PageSize = sampleScan
	}
	keys := make([]string, 0, n)
	for scanned := 0; ; {
		page, err := objs.List(ctx, r)
		if err != nil {
			return nil, err
		}
		for _, o := range page.Objects {
			path := strings.TrimPrefix(o.Key, prefix)
			if match == nil || match(path, o.Size, o.LastModified) {
				keys = append(keys, o.Key)
				if len(keys) == n {
					return keys, nil
				}
			}
		}
		scanned += len(page.Objects)
		if match == nil || page.NextToken == "" || scanned >= sampleScan {
			return keys, nil
		}
		r.Token = page.NextToken
	}
}

func (s jobStore) Read(
	ctx context.Context, connID, bucket, key string, ck *source.CustomerKey,
) error {
	objs, err := s.objects(ctx, connID, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	_, err = objs.Head(ctx, source.ObjectRef{Key: key}, source.ReadOptions{CustomerKey: ck})
	return err
}

func (s jobStore) KnownCustomerKey(
	ctx context.Context, connID, bucket, prefix string, recheck, examples int,
) (jobs.Remembered, error) {
	n, err := s.needingKey(ctx, connID, bucket, prefix, recheck, examples)
	return jobs.Remembered{Count: n.Count, Examples: n.Examples}, err
}

// DeletesRecoverable is false for a storage that cannot tell.
func (s jobStore) DeletesRecoverable(ctx context.Context, connID, bucket string) (bool, error) {
	objs, err := s.objects(ctx, connID, bucket)
	if err != nil {
		return false, err
	}
	defer objs.Close()
	rd, ok := objs.(source.RecoverableDeletes)
	if !ok {
		return false, nil
	}
	return rd.DeletesRecoverable(ctx)
}

func (s jobStore) CheckWrites(ctx context.Context, connID, bucket string) error {
	objs, err := s.objects(ctx, connID, bucket)
	if err != nil {
		return err
	}
	defer objs.Close()
	return source.CheckWrites(ctx, objs)
}
