package models

import (
	"errors"
	"fmt"
	"os"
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
	FinalPath string
	Size      int64
	Written   int64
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

// Finalize closes the temporary file and renames it to its real name. Call
// it once Done reports true.
func (f *IncomingFile) Finalize() error {
	if err := f.Temp.Close(); err != nil {
		return fmt.Errorf("filetransfer: close %s: %w", f.TempPath, err)
	}
	if err := os.Rename(f.TempPath, f.FinalPath); err != nil {
		return fmt.Errorf("filetransfer: rename %s: %w", f.TempPath, err)
	}
	return nil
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

// Finished reports whether the transfer has stopped for good.
func (t FileTransfer) Finished() bool { return t.State != FileTransferActive }
