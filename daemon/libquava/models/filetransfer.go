package models

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"libquava/protocol"
)

type OutgoingFile struct {
	File     *os.File
	Name     string
	Size     int64
	MimeType string
}

func (f *OutgoingFile) Read(buf []byte) (int, error) { return f.File.Read(buf) }

func (f *OutgoingFile) Close() error { return f.File.Close() }

type IncomingFile struct {
	Temp      *os.File
	TempPath  string
	FinalPath string // the name it is expected to get; Finalize may pick the next free one
	Size      int64
	Written   int64
	// Name is the requested file name and Index its DedupedName number
	// FinalPath was picked with; Finalize carries on from there if that
	// name was taken meanwhile.
	Name  string
	Index int
}

// Write appends chunk to the file. A chunk that would push the file past
// its declared size is rejected rather than written - the declared size
// comes from the FTFilePush announcement this transfer was accepted under.
func (f *IncomingFile) Write(chunk []byte) error {
	if f.Written+int64(len(chunk)) > f.Size {
		return errors.New("filetransfer: chunk exceeds declared file Size")
	}

	n, err := f.Temp.Write(chunk)
	f.Written += int64(n)
	if err != nil {
		return fmt.Errorf("filetransfer: write %s: %w", f.TempPath, err)
	}
	return nil
}

// Done reports whether every declared byte has been Written.
func (f *IncomingFile) Done() bool { return f.Written >= f.Size }

// maxDedupe bounds how many " (n)" names are tried before giving up.
const maxDedupe = 10000

// Finalize closes the temporary file and publishes it under its real name,
// never replacing a file already there: if something - another transfer,
// another program - took FinalPath meanwhile, the next free deduplicated
// name is used and FinalPath updated. Call it once Done reports true.
func (f *IncomingFile) Finalize() error {
	if err := f.Temp.Close(); err != nil {
		return fmt.Errorf("filetransfer: close %s: %w", f.TempPath, err)
	}
	dir, name, index := filepath.Dir(f.FinalPath), f.Name, f.Index
	if name == "" {
		name, index = filepath.Base(f.FinalPath), 0
	}
	for i := index; i < index+maxDedupe; i++ {
		candidate := filepath.Join(dir, DedupedName(name, i))
		err := RenameNoReplace(f.TempPath, candidate)
		if err == nil {
			f.FinalPath, f.Index = candidate, i
			return nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("filetransfer: publish %s: %w", candidate, err)
		}
	}
	return fmt.Errorf("filetransfer: no free name for %s in %s", name, dir)
}

// DedupedName is name with " (i)" before its extension; i == 0 is name itself.
func DedupedName(name string, i int) string {
	if i == 0 {
		return name
	}
	ext := filepath.Ext(name)
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
}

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

// Abort closes and removes the temporary file, discarding whatever was
// Written so far. Call it when a transfer is rejected, cancelled, or fails
// partway.
func (f *IncomingFile) Abort() {
	_ = f.Temp.Close()
	_ = os.Remove(f.TempPath)
}

// Destination is where the file will be once Finalize succeeds.
func (f *IncomingFile) Destination() string { return f.FinalPath }

// FileTransfer is one push in either direction, as the daemon reports it
// over IPC and shows it in desktop notifications.
type FileTransfer struct {
	ID           string `json:"id"` // hex transaction ID of the FTFilePush
	PeerDeviceID string `json:"peer_device_id"`
	PeerName     string `json:"peer_name,omitempty"`
	Direction    string `json:"direction"` // FileTransferSend or FileTransferReceive
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	Bytes        int64  `json:"bytes"` // transferred and acknowledged so far
	// Rate is bytes per second: recent speed while moving, 0 while paused,
	// the average over the whole transfer once done.
	Rate     int64  `json:"rate"`
	State    string `json:"state"` // FileTransferActive, ...Done, ...Failed, ...Cancelled
	Paused   bool   `json:"paused"`
	PausedBy string `json:"paused_by,omitempty"` // "local" or "peer"
	Error    string `json:"error,omitempty"`
	// Path is the local file: the one sent, or where a received one was saved.
	Path      string `json:"path,omitempty"`
	StartedAt int64  `json:"started_at"` // unix milliseconds
	UpdatedAt int64  `json:"updated_at"`
}

const (
	FileTransferSend    = "send"
	FileTransferReceive = "receive"

	FileTransferActive    = "active"
	FileTransferDone      = "done"
	FileTransferFailed    = "failed"
	FileTransferCancelled = "cancelled"

	FileTransferPausedLocal = "local"
	FileTransferPausedPeer  = "peer"
)

// Things a user can do to a transfer in progress, from the CLI or a
// desktop notification's buttons.
const (
	FileTransferActionPause  = "pause"
	FileTransferActionResume = "resume"
	FileTransferActionCancel = "cancel"
)

// Finished reports whether the transfer has stopped for good.
func (t FileTransfer) Finished() bool { return t.State != FileTransferActive }

type TransferConn interface {
	Write(ctx context.Context, msg protocol.Message) error
	Request(ctx context.Context, msg protocol.Message) (protocol.Message, error)
	Subscribe(transactionID []byte, buffer int) (messages <-chan protocol.Message, unsubscribe func())
	Done() <-chan struct{}
}

type IncomingSink interface {
	Write(chunk []byte) error
	Done() bool
	Finalize() error
	Abort()
	Destination() string
}

type PushRequest struct {
	Filename  string
	Size      int64
	MimeType  string
	Directory string
}

type TransferEvent struct {
	ID        string
	Direction string
	Name      string
	Size      int64
	Bytes     int64
	State     string
	Paused    bool
	PausedBy  string
	Err       string
	Path      string
}

type BrowseRequest struct {
	Op        string
	Path      string
	Target    string
	Recursive bool
}

type BrowseReply struct {
	Err     *BrowseError
	Entries []BrowseEntry
	Entry   *BrowseEntry
}
