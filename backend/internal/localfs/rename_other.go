//go:build !linux && !darwin && !windows

package localfs

import "errors"

func RenameNew(part, dst string) error {
	return errors.ErrUnsupported
}
