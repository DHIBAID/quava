package filetransfer

import (
	"errors"
	"fmt"
	"libquava/models"
	"os"
	"path/filepath"
)

func (s *Service) OpenIncoming(filename string, size int64) (*models.IncomingFile, error) {
	if size < 0 {
		return nil, errors.New("filetransfer: negative size")
	}

	base := filepath.Base(filepath.Clean(filename))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return nil, errors.New("filetransfer: invalid filename")
	}

	finalPath, index, err := s.dedupedPath(base)
	if err != nil {
		return nil, err
	}

	// The staging file gets a unique hidden name of its own, created
	// exclusively, so it never shares a name with a final file or with
	// another transfer's staging file, in this session or another. Picking
	// the final name only predicts it: Finalize publishes without replacing
	// and moves on to the next free name if this one was taken meanwhile.
	temp, err := os.CreateTemp(s.Directory, ".quava-*.part")
	if err != nil {
		return nil, fmt.Errorf("filetransfer: create %s: %w", finalPath, err)
	}

	return &models.IncomingFile{Temp: temp, TempPath: temp.Name(), FinalPath: finalPath, Size: size, Name: base, Index: index}, nil
}

func (s *Service) dedupedPath(base string) (string, int, error) {
	for i := 0; ; i++ {
		path := filepath.Join(s.Directory, models.DedupedName(base, i))
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", 0, fmt.Errorf("filetransfer: stat %s: %w", path, err)
		}
		return path, i, nil
	}
}
