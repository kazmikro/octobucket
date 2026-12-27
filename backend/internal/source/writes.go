package source

import (
	"context"

	"octobucket/backend/internal/rpc"
)

// WriteGuard is an Objects that can refuse every write into it for a while,
// for a reason of the bucket rather than of an object: S3 refuses writes
// into a bucket that lifecycle rules are emptying, since the provider would
// delete what is written. The core asks it once per operation, before the
// operation writes anything: uploads, copies and moves into the bucket, new
// folders, restored and promoted versions, sync jobs that write into it.
type WriteGuard interface {
	// CheckWrites returns a *WritesRefusedError when writes are refused, nil
	// when they are allowed and another error when the storage cannot tell;
	// the caller writes nothing then either.
	CheckWrites(ctx context.Context) error
}

// WritesRefusedError is the refusal of a WriteGuard: an rpc error with a
// code clients translate (data.detail) and the values its text shows.
type WritesRefusedError struct {
	Err *rpc.Error
}

func (e *WritesRefusedError) Error() string { return e.Err.Error() }

func (e *WritesRefusedError) Unwrap() error { return e.Err }

// CheckWrites asks objs whether it takes writes now; an Objects without a
// WriteGuard always does.
func CheckWrites(ctx context.Context, objs Objects) error {
	if g, ok := objs.(WriteGuard); ok {
		return g.CheckWrites(ctx)
	}
	return nil
}
