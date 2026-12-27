package source

import (
	"errors"
	"fmt"
	"path"
)

// SwapOps are the calls of a storage Swap and PutBack work with, on paths
// as the storage takes them.
type SwapOps struct {
	// Rename may refuse an existing target; one that replaces it is fine too.
	Rename func(from, to string) error
	Remove func(p string) error
	Exists func(p string) (bool, error)
}

// Swap puts the file from in the place of the file target where a rename
// refuses an existing target, without removing target before from has its
// name: target stands aside as backup (BackupName), from is renamed to
// target, backup is removed. It is not one step: in between no file is
// named target, and after an error target may be the one named backup. The
// caller then calls PutBack, with the calls of another session where the
// session itself may be what failed.
func Swap(ops SwapOps, from, target, backup string) error {
	if err := ops.Rename(target, backup); err != nil {
		return err
	}
	if err := ops.Rename(from, target); err != nil {
		return err
	}
	// The replacement is done; a backup the storage keeps is a hidden copy
	// of the earlier content.
	_ = ops.Remove(backup)
	return nil
}

// PutBack ends a Swap that failed with cause: a target that stood aside
// gets its name back. It returns cause when target is as it was before the
// Swap, and a *DisplacedError when it is not or cannot be told.
func PutBack(ops SwapOps, target, backup string, cause error) error {
	var aside bool
	taken, err := ops.Exists(target)
	if err == nil {
		aside, err = ops.Exists(backup)
	}
	switch {
	case err != nil:
	case taken && !aside:
		return cause
	case !taken:
		// Also where no backup is seen: a storage that hides it must not
		// pass for one where nothing stood aside.
		if err = ops.Rename(backup, target); err == nil {
			return cause
		}
	}
	return &DisplacedError{Name: path.Base(target), Backup: path.Base(backup), Found: aside, Cause: errors.Join(cause, err)}
}

// DisplacedError is a replacement that stopped midway and could not be
// undone: the earlier content of the file Name is in the file Backup next
// to it, no longer under its own name. It wraps nothing, so that it is
// never taken for the cancellation or refusal that caused it.
type DisplacedError struct {
	Name   string
	Backup string
	// Found is false where the storage could not be asked whether Backup
	// is there.
	Found bool
	Cause error
}

func (e *DisplacedError) Error() string {
	if !e.Found {
		return fmt.Sprintf("replacing %s failed midway; if it is missing, its earlier content is in %s next to it: %v",
			e.Name, e.Backup, e.Cause)
	}
	return fmt.Sprintf("replacing %s failed midway; its earlier content is in %s next to it: %v",
		e.Name, e.Backup, e.Cause)
}
