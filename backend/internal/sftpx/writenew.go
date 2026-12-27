package sftpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"

	"github.com/pkg/sftp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

func requireHardLink(c *sftp.Client) error {
	if _, ok := c.HasExtension("hardlink@openssh.com"); !ok {
		return rpc.Errorf(rpc.KindNotImplemented, "this server cannot publish a file without overwriting")
	}
	return nil
}

func (f *files) CheckUploadIfAbsent(ctx context.Context, _ int64) error {
	return f.do(ctx, requireHardLink)
}

// Some v3 servers implement even plain RENAME with a replacing rename.
// A hard link publishes the complete file and cannot clobber another name.
func (f *files) WriteNew(ctx context.Context, p string, r io.Reader) error {
	dst, err := f.abs(p)
	if err != nil {
		return err
	}
	clean, _ := source.CleanPath(p)
	if clean == "" {
		return fmt.Errorf("the root is a folder: %w", source.ErrExists)
	}
	tmp := path.Join(path.Dir(dst), source.TempName(path.Base(dst)))
	created := false
	err = f.do(ctx, func(c *sftp.Client) error {
		if err := requireHardLink(c); err != nil {
			return err
		}
		if err := f.checkParents(c, clean); err != nil {
			return err
		}
		file, err := c.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
		if err != nil {
			return mapErr(err)
		}
		created = true
		if err := copyInto(ctx, file, r); err != nil {
			return err
		}
		if err := f.checkParents(c, clean); err != nil {
			return err
		}
		if err := c.Link(tmp, dst); err != nil {
			if _, statErr := c.Lstat(dst); statErr == nil {
				return fmt.Errorf("%s: %w", p, source.ErrExists)
			}
			return mapErr(err)
		}
		return nil
	})
	if created {
		cleanup, cancel := cleanupContext(ctx)
		defer cancel()
		removeErr := f.do(cleanup, func(c *sftp.Client) error {
			if err := f.checkParents(c, clean); err != nil {
				return err
			}
			return mapErr(c.Remove(tmp))
		})
		if !errors.Is(removeErr, source.ErrNotFound) && removeErr != nil {
			return errors.Join(err, removeErr)
		}
	}
	return err
}
