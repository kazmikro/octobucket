package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// LockFile is the file in the config directory that a running octod holds
// locked.
const LockFile = "octod.lock"

// ErrLocked means another process holds the config directory.
var ErrLocked = errors.New("the config directory is in use by another octod")

// DirLock is an exclusive OS lock on a config directory. The OS drops it
// when the process ends, however it ends, so a crash leaves no stale lock.
type DirLock struct {
	f *os.File
}

// LockDir takes the lock of dir without waiting: ErrLocked if another
// process, or another LockDir in this one, holds it.
func LockDir(dir string) (*DirLock, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, LockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return &DirLock{f: f}, nil
}

// Release unlocks the directory; call it once.
func (l *DirLock) Release() error {
	return errors.Join(unlockFile(l.f), l.f.Close())
}
