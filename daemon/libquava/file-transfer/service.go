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

// CheckWritable makes sure files can be created in the directory: creating
// it can succeed, or it can already exist, without this user being allowed
// to write into it.
func (s *Service) CheckWritable() error {
	probe, err := os.CreateTemp(s.Directory, ".quava-check-*")
	if err != nil {
		return fmt.Errorf("filetransfer: can't save files in %s: %w", s.Directory, err)
	}
	name := probe.Name()
	_ = probe.Close()
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("filetransfer: can't remove files in %s: %w", s.Directory, err)
	}
	return nil
}
