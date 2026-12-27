package localfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// RenameNew uses the atomic renamex_np(RENAME_EXCL) operation.
func RenameNew(part, dst string) error {
	err := unix.RenamexNp(part, dst, unix.RENAME_EXCL)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
		return errors.ErrUnsupported
	}
	return err
}
