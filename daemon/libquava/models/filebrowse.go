package models

import "time"

// BrowseEntry is one file or folder in a folder the phone shares.
type BrowseEntry struct {
	Name     string
	Dir      bool
	Size     int64
	Modified time.Time
	Writable bool
	Mode     uint32 // Unix permission bits; 0 when the other side has none
}

// Browse operation names, sent as FTFileOp's op field.
const (
	BrowseOpRoots    = "roots"    // the shared folders, as entries
	BrowseOpList     = "list"     // a folder's entries
	BrowseOpStat     = "stat"     // one entry
	BrowseOpOpen     = "open"     // a handle for reading and writing
	BrowseOpCreate   = "create"   // a new empty file, opened "rw"
	BrowseOpWrite    = "write"    // bytes at an offset; result: count written
	BrowseOpClose    = "close"    // releases a handle
	BrowseOpMkdir    = "mkdir"    // a new folder
	BrowseOpDelete   = "delete"   // a file, or an empty folder
	BrowseOpRename   = "rename"   // to a new path, replacing what is there
	BrowseOpTruncate = "truncate" // to a size
	// BrowseOpPull asks the side being browsed to push a file back, through
	// the ordinary push path (progress, pause, cancel, notifications).
	BrowseOpPull = "pull"
)

// Browse failure codes, so the host can answer the kernel with the right
// errno instead of a generic I/O error.
const (
	BrowseErrNotFound    = "notfound"
	BrowseErrExists      = "exists"
	BrowseErrNotDir      = "notdir"
	BrowseErrIsDir       = "isdir"
	BrowseErrNotEmpty    = "notempty"
	BrowseErrDenied      = "denied"
	BrowseErrReadOnly    = "readonly"
	BrowseErrCrossFolder = "crossfolder" // a rename between two shared folders
	BrowseErrUnsupported = "unsupported"
	BrowseErrBusy        = "busy"
	BrowseErrIO          = "io"
)

// BrowseError is a failed browse request, as the phone reported it.
type BrowseError struct {
	Code   string
	Reason string
}

func (e *BrowseError) Error() string {
	if e.Reason != "" {
		return "browse: " + e.Reason
	}
	return "browse: " + e.Code
}
