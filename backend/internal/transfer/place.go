package transfer

import (
	"errors"

	"octobucket/backend/internal/localfs"
)

// A downloaded part is a private temporary file, so it can be published
// with a hard link where atomic exclusive rename is unavailable.
func moveNoReplace(part, dst string) error {
	err := localfs.RenameNew(part, dst)
	if errors.Is(err, errors.ErrUnsupported) {
		return linkThenRemove(part, dst)
	}
	return err
}
