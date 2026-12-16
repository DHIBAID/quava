package filetransfer

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

type Service struct {
	Directory string
}

// NewService opens the file-transfer root directory, creating it if it does
// not exist yet.
func NewService(dir string) (*Service, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("filetransfer: empty directory")
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("filetransfer: create %s: %w", dir, err)
	}

	return &Service{
		Directory: dir,
	}, nil
}
