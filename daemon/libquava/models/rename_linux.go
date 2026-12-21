package models

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// RenameNoReplace renames oldpath to newpath atomically, failing with an
// error matching fs.ErrExist instead of replacing whatever is at newpath. A
// filesystem without renameat2's RENAME_NOREPLACE gets a hard link and an
// unlink instead, which can't replace either (files only).
func RenameNoReplace(oldpath, newpath string) error {
	err := unix.Renameat2(unix.AT_FDCWD, oldpath, unix.AT_FDCWD, newpath, unix.RENAME_NOREPLACE)
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.ENOTSUP) {
		if info, statErr := os.Lstat(oldpath); statErr == nil && !info.IsDir() {
			if err := os.Link(oldpath, newpath); err != nil {
				return err
			}
			return os.Remove(oldpath)
		}
	}
	return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
}
