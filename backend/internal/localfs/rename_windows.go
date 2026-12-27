package localfs

import "golang.org/x/sys/windows"

// RenameNew calls MoveFileEx without MOVEFILE_REPLACE_EXISTING: it fails
// with ERROR_ALREADY_EXISTS (matches fs.ErrExist) instead of replacing dst.
// Unlike a hard link it also works on FAT, exFAT and network shares.
func RenameNew(part, dst string) error {
	from, err := windows.UTF16PtrFromString(part)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}
