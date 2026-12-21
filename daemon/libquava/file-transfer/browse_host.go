package filetransfer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"libquava/models"
	"libquava/protocol"
)

func HostRoots() []models.BrowseEntry {
	roots := []models.BrowseEntry{}
	if home, err := os.UserHomeDir(); err == nil {
		if entry, err := HostStat(home); err == nil {
			entry.Name = home
			roots = append(roots, entry)
		}
	}
	if entry, err := HostStat("/"); err == nil {
		entry.Name = "/"
		roots = append(roots, entry)
	}
	return roots
}

func HostList(path string) ([]models.BrowseEntry, error) {
	path, err := hostPath(path)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(path)
	if err != nil {
		return nil, hostError(err)
	}
	entries := make([]models.BrowseEntry, 0, len(items))
	for _, item := range items {
		entry, err := HostStat(filepath.Join(path, item.Name()))
		if err != nil {
			entry = models.BrowseEntry{Name: item.Name(), Dir: item.IsDir()}
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

func HostStat(path string) (models.BrowseEntry, error) {
	path, err := hostPath(path)
	if err != nil {
		return models.BrowseEntry{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return models.BrowseEntry{}, hostError(err)
	}
	return models.BrowseEntry{
		Name:     filepath.Base(path),
		Dir:      info.IsDir(),
		Size:     info.Size(),
		Modified: info.ModTime(),
		Writable: syscall.Access(path, 2 /* W_OK */) == nil,
		Mode:     uint32(info.Mode().Perm()),
	}, nil
}

func HostMkdir(path string) error {
	path, err := hostPath(path)
	if err != nil {
		return err
	}
	return hostError(os.Mkdir(path, 0o755))
}

func HostDelete(path string, recursive bool) error {
	path, err := hostPath(path)
	if err != nil {
		return err
	}
	link, err := os.Lstat(path)
	if err != nil {
		return hostError(err)
	}
	if link.Mode()&fs.ModeSymlink == 0 {
		if info, err := os.Stat(path); err == nil {
			if root, err := os.Stat("/"); err == nil && os.SameFile(info, root) {
				return &models.BrowseError{Code: protocol.BrowseErrDenied, Reason: "not the whole filesystem"}
			}
			if home, err := os.UserHomeDir(); err == nil {
				if homeInfo, err := os.Stat(home); err == nil && os.SameFile(info, homeInfo) {
					return &models.BrowseError{Code: protocol.BrowseErrDenied, Reason: "not the whole home folder"}
				}
			}
		}
	}
	if recursive {
		return hostError(os.RemoveAll(path))
	}
	return hostError(os.Remove(path))
}

func HostRename(path, target string) error {
	path, err := hostPath(path)
	if err != nil {
		return err
	}
	target, err = hostPath(target)
	if err != nil {
		return err
	}
	if err := models.RenameNoReplace(path, target); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &models.BrowseError{Code: protocol.BrowseErrExists, Reason: filepath.Base(target) + " already exists"}
		}
		return hostError(err)
	}
	return nil
}

func HostFile(path string) (string, error) {
	path, err := hostPath(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", hostError(err)
	}
	if info.IsDir() {
		return "", &models.BrowseError{Code: protocol.BrowseErrIsDir, Reason: "folders can't be sent yet; open it and pick files"}
	}
	if !info.Mode().IsRegular() {
		return "", &models.BrowseError{Code: protocol.BrowseErrUnsupported, Reason: "not a regular file"}
	}
	file, err := os.Open(path)
	if err != nil {
		return "", hostError(err)
	}
	_ = file.Close()
	return path, nil
}

func HostDirectory(path string) (string, error) {
	path, err := hostPath(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", hostError(err)
	}
	if !info.IsDir() {
		return "", &models.BrowseError{Code: protocol.BrowseErrNotDir, Reason: "not a folder"}
	}
	return path, nil
}

func hostPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", &models.BrowseError{Code: protocol.BrowseErrNotFound, Reason: "paths here are absolute"}
	}
	return filepath.Clean(path), nil
}

func hostError(err error) error {
	if err == nil {
		return nil
	}
	code := protocol.BrowseErrIO
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code = protocol.BrowseErrNotFound
	case errors.Is(err, fs.ErrExist):
		code = protocol.BrowseErrExists
	case errors.Is(err, fs.ErrPermission):
		code = protocol.BrowseErrDenied
	case errors.Is(err, syscall.ENOTDIR):
		code = protocol.BrowseErrNotDir
	case errors.Is(err, syscall.EISDIR):
		code = protocol.BrowseErrIsDir
	case errors.Is(err, syscall.ENOTEMPTY):
		code = protocol.BrowseErrNotEmpty
	case errors.Is(err, syscall.EROFS):
		code = protocol.BrowseErrReadOnly
	case errors.Is(err, syscall.EXDEV):
		code = protocol.BrowseErrCrossFolder
	}
	var pathErr *fs.PathError
	reason := err.Error()
	if errors.As(err, &pathErr) {
		reason = pathErr.Err.Error()
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		reason = linkErr.Err.Error()
	}
	return &models.BrowseError{Code: code, Reason: reason}
}
