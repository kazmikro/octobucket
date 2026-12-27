//go:build linux || darwin

package config

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// A flock belongs to the open file, not to the process: a second open of the
// same path in this process conflicts too.
func lockFile(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrLocked
	}
	return err
}

func unlockFile(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}
