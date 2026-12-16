package filetransfer

import (
	"errors"
	"fmt"
	"libquava/models"
	"os"
	"path/filepath"
	"strings"
)

func (s *Service) OpenIncoming(filename string, size int64) (*models.IncomingFile, error) {
	if size < 0 {
		return nil, errors.New("filetransfer: negative size")
	}

	base := filepath.Base(filepath.Clean(filename))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return nil, errors.New("filetransfer: invalid filename")
	}

	finalPath, err := s.dedupedPath(base)
	if err != nil {
		return nil, err
	}

	temp, err := os.OpenFile(finalPath+".part", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("filetransfer: create %s: %w", finalPath, err)
	}

	return &models.IncomingFile{Temp: temp, TempPath: finalPath + ".part", FinalPath: finalPath, Size: size}, nil
}

func (s *Service) dedupedPath(base string) (string, error) {
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	for i := 0; ; i++ {
		candidate := base
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		path := filepath.Join(s.Directory, candidate)

		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("filetransfer: stat %s: %w", path, err)
		}
		if _, err := os.Lstat(path + ".part"); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("filetransfer: stat %s: %w", path+".part", err)
		}

		return path, nil
	}
}
