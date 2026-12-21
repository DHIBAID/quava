package models

import (
	"os"

	"golang.org/x/sys/windows"
)

// RenameNoReplace renames oldpath to newpath atomically, failing with an
// error matching fs.ErrExist instead of replacing whatever is at newpath.
// MoveFileEx without MOVEFILE_REPLACE_EXISTING never replaces.
func RenameNoReplace(oldpath, newpath string) error {
	from, err := windows.UTF16PtrFromString(oldpath)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	to, err := windows.UTF16PtrFromString(newpath)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	if err := windows.MoveFileEx(from, to, 0); err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	return nil
}
