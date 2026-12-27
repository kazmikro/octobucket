// Package config resolves where octod keeps its non-secret state.
package config

import (
	"os"
	"path/filepath"
)

// Dir returns the configuration directory: $OCTOD_CONFIG_DIR, else octobucket
// in os.UserConfigDir ($XDG_CONFIG_HOME or ~/.config on Linux,
// ~/Library/Application Support on macOS).
func Dir() (string, error) {
	if d := os.Getenv("OCTOD_CONFIG_DIR"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "octobucket"), nil
}

// WriteFileAtomic writes data to path via a temp file + rename, mode 0600.
func WriteFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
