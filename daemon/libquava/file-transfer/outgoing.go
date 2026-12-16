package filetransfer

import (
	"fmt"
	"libquava/models"
	"mime"
	"os"
	"path/filepath"
)

// OpenOutgoing opens a local file to push, reporting the fields an
// FTFilePush announcement needs: its basename (never the full path, which
// may reveal local directory structure the peer has no business seeing),
// size, and a best-effort MIME type guessed from its extension.
func OpenOutgoing(path string) (*models.OutgoingFile, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("filetransfer: open %s: %w", path, err)
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("filetransfer: stat %s: %w", path, err)
	}
	
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("filetransfer: %s is not a regular file", path)
	}

	return &models.OutgoingFile{
		File:     file,
		Name:     filepath.Base(path),
		Size:     info.Size(),
		MimeType: mime.TypeByExtension(filepath.Ext(path)),
	}, nil
}

