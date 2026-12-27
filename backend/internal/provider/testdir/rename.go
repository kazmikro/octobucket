package testdir

import (
	"context"
	"errors"
	"syscall"

	"octobucket/backend/internal/localfs"
	"octobucket/backend/internal/source"
)

func (f *files) RenameNew(ctx context.Context, from, to string) error {
	return f.call(ctx, func() error {
		src, err := f.abs(from)
		if err != nil {
			return err
		}
		dst, err := f.abs(to)
		if err != nil {
			return err
		}
		return mapErr(localfs.RenameNew(src, dst))
	})
}

func (f *files) RemoveEmptyDir(ctx context.Context, dir string) error {
	return f.call(ctx, func() error {
		abs, err := f.abs(dir)
		if err != nil {
			return err
		}
		err = mapErr(syscall.Rmdir(abs))
		if errors.Is(err, source.ErrNotFound) || errors.Is(err, source.ErrNotEmpty) {
			return nil
		}
		return err
	})
}
