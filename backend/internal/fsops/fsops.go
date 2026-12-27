// Package fsops builds the operations of the browser on top of source.Files,
// once for every kind: walking a tree, removing it, copying files and trees.
package fsops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"octobucket/backend/internal/source"
)

// WalkFunc is called for every entry under the walked folder, parents before
// their entries. Returning SkipDir from a folder skips its entries.
type WalkFunc func(e source.Entry) error

// SkipDir skips the entries of the folder WalkFunc was called with.
var SkipDir = errors.New("skip this folder")

// Walk visits the entries under dir (not dir itself), sorted by path within a
// folder. It never goes through a link to a folder (ListDescent).
func Walk(ctx context.Context, f source.Files, dir string, fn WalkFunc) error {
	entries, err := ListDescent(ctx, f, dir)
	if err != nil {
		return err
	}
	sortEntries(entries)
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := fn(e)
		switch {
		case errors.Is(err, SkipDir):
			continue
		case err != nil:
			return err
		}
		if e.IsDir {
			if err := Walk(ctx, f, e.Path, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// RemoveAll deletes p and, for a folder, everything in it. A missing p is not
// an error. removed is called after each deleted file.
func RemoveAll(ctx context.Context, f source.Files, p string, removed func(source.Entry)) error {
	if rm, ok := f.(source.FolderRemover); ok {
		return rm.RemoveFolder(ctx, p, false, removed)
	}
	e, err := f.Stat(ctx, p)
	switch {
	case errors.Is(err, source.ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	if e.IsDir {
		if err := removeTree(ctx, f, e.Path, removed); err != nil {
			return err
		}
	}
	if err := f.Remove(ctx, p); err != nil && !errors.Is(err, source.ErrNotFound) {
		return err
	}
	if !e.IsDir && removed != nil {
		removed(e)
	}
	return nil
}

// ListDescent lists dir for an operation that goes into its folders: with
// source.DescentLister where the Files has it, else with List.
func ListDescent(ctx context.Context, f source.Files, dir string) ([]source.Entry, error) {
	if dl, ok := f.(source.DescentLister); ok {
		return dl.ListDescent(ctx, dir)
	}
	return f.List(ctx, dir)
}

func removeTree(ctx context.Context, f source.Files, dir string, removed func(source.Entry)) error {
	entries, err := ListDescent(ctx, f, dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.IsDir {
			if err := removeTree(ctx, f, e.Path, removed); err != nil {
				return err
			}
		}
		if err := f.Remove(ctx, e.Path); err != nil && !errors.Is(err, source.ErrNotFound) {
			return err
		}
		if !e.IsDir && removed != nil {
			removed(e)
		}
	}
	return nil
}

// Exists tells whether p exists.
func Exists(ctx context.Context, f source.Files, p string) (bool, error) {
	_, err := f.Stat(ctx, p)
	switch {
	case errors.Is(err, source.ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// CopyFile copies the file from to the file to within one storage: on the
// server where the storage can, otherwise through this computer. The parent
// of to must exist. progress, when not nil, gets the bytes copied so far.
func CopyFile(ctx context.Context, f source.Files, from, to string, progress func(int64)) error {
	if sc, ok := f.(source.ServerCopier); ok {
		if err := sc.Copy(ctx, from, to); err != nil {
			return err
		}
		if progress != nil {
			if e, err := f.Stat(ctx, to); err == nil {
				progress(e.Size)
			}
		}
		return nil
	}
	return StreamFile(ctx, f, from, f, to, progress)
}

// StreamFile copies a file through this computer, between two storages or
// within one.
func StreamFile(ctx context.Context, src source.Files, from string, dst source.Files, to string,
	progress func(int64)) error {
	r, err := src.Open(ctx, from, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", from, err)
	}
	defer r.Close()
	var in io.Reader = r
	if progress != nil {
		in = &CountingReader{R: r, Progress: progress}
	}
	if err := dst.Write(ctx, to, in); err != nil {
		return fmt.Errorf("write %s: %w", to, err)
	}
	return nil
}

// CopyTree copies the file or folder from to to within one storage, folders
// with everything in them. copied is called after each copied file with its
// source entry.
func CopyTree(ctx context.Context, f source.Files, from, to string, copied func(source.Entry)) error {
	if IsWithin(to, from) {
		return fmt.Errorf("copy %s into itself: %w", from, source.ErrExists)
	}
	e, err := f.Stat(ctx, from)
	if err != nil {
		return err
	}
	if !e.IsDir {
		if err := CopyFile(ctx, f, from, to, nil); err != nil {
			return err
		}
		if copied != nil {
			copied(e)
		}
		return nil
	}
	if err := f.Mkdir(ctx, to); err != nil {
		return err
	}
	return Walk(ctx, f, from, func(e source.Entry) error {
		target := JoinUnder(to, from, e.Path)
		if e.IsDir {
			return f.Mkdir(ctx, target)
		}
		if err := CopyFile(ctx, f, e.Path, target, nil); err != nil {
			return err
		}
		if copied != nil {
			copied(e)
		}
		return nil
	})
}

// JoinUnder moves p, which is within base, under to: JoinUnder("b", "a",
// "a/x/y") is "b/x/y".
func JoinUnder(to, base, p string) string {
	rel := strings.TrimPrefix(strings.TrimPrefix(p, base), "/")
	if base == "" {
		rel = p
	}
	return source.JoinPath(to, rel)
}

// CountingReader reports the bytes read so far after every read.
type CountingReader struct {
	R        io.Reader
	Progress func(int64)
	n        int64
}

func (c *CountingReader) Read(p []byte) (int, error) {
	n, err := c.R.Read(p)
	c.n += int64(n)
	if n > 0 {
		c.Progress(c.n)
	}
	return n, err
}

// IsWithin tells whether p is base or inside it.
func IsWithin(p, base string) bool {
	return base == "" || p == base || strings.HasPrefix(p, base+"/")
}

func sortEntries(es []source.Entry) {
	slices.SortFunc(es, func(a, b source.Entry) int { return strings.Compare(a.Path, b.Path) })
}
