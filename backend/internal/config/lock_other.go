//go:build !linux && !darwin && !windows

package config

import (
	"errors"
	"os"
)

// Unlocked, two backends would overwrite each other's state: octod does not
// start here rather than run unprotected.
func lockFile(*os.File) error {
	return errors.ErrUnsupported
}

func unlockFile(*os.File) error {
	return nil
}
