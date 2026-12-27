package localfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// RenameNew uses atomic RENAME_NOREPLACE.
func RenameNew(part, dst string) error {
	err := unix.Renameat2(unix.AT_FDCWD, part, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		return errors.ErrUnsupported
	}
	return err
}
