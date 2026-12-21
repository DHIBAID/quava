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
