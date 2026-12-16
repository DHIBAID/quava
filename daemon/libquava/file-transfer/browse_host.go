package filetransfer

// Being browsed: the phone's file explorer reading and changing this
// computer's files, with the daemon user's own permissions. Paths are
// absolute paths on this computer. Whether a phone may do this at all is
// the daemon's call (config.BrowseAllowed); these only carry it out.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"libquava/models"
)

// HostRoots is where the explorer starts: the home folder, then the whole
// filesystem.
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

// HostList lists a folder, folders first, then by name. Entries the user
// cannot stat (a dangling link, say) are still listed, by name.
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

// HostStat describes one file or folder. Links are followed, so a link to a
// folder opens like a folder.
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

// HostMkdir makes a folder.
func HostMkdir(path string) error {
	path, err := hostPath(path)
	if err != nil {
		return err
	}
	return hostError(os.Mkdir(path, 0o755))
}

// HostDelete deletes a file, or a folder: an empty one, or with everything
// in it when recursive.
func HostDelete(path string, recursive bool) error {
	path, err := hostPath(path)
	if err != nil {
		return err
	}
	if path == "/" {
		return &models.BrowseError{Code: models.BrowseErrDenied, Reason: "not the whole filesystem"}
	}
	if home, _ := os.UserHomeDir(); path == home {
		return &models.BrowseError{Code: models.BrowseErrDenied, Reason: "not the whole home folder"}
	}
	if recursive {
		if _, err := os.Lstat(path); err != nil {
			return hostError(err)
		}
		return hostError(os.RemoveAll(path))
	}
	return hostError(os.Remove(path))
}

// HostRename moves a file or folder. Unlike a mounted disk it refuses to
// replace something already at the target: from a phone, that is far more
// likely a slip than a wish.
func HostRename(path, target string) error {
	path, err := hostPath(path)
	if err != nil {
		return err
	}
	target, err = hostPath(target)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(target); err == nil {
		return &models.BrowseError{Code: models.BrowseErrExists, Reason: filepath.Base(target) + " already exists"}
	}
	return hostError(os.Rename(path, target))
}

// HostFile checks that a path is a regular file, for sending to the phone.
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
		return "", &models.BrowseError{Code: models.BrowseErrIsDir, Reason: "folders can't be sent yet; open it and pick files"}
	}
	if !info.Mode().IsRegular() {
		return "", &models.BrowseError{Code: models.BrowseErrUnsupported, Reason: "not a regular file"}
	}
	return path, nil
}

// HostDirectory checks that a path is a folder this user can write into,
// for an upload from the phone's explorer.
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
		return "", &models.BrowseError{Code: models.BrowseErrNotDir, Reason: "not a folder"}
	}
	return path, nil
}

func hostPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", &models.BrowseError{Code: models.BrowseErrNotFound, Reason: "paths here are absolute"}
	}
	return filepath.Clean(path), nil
}

// hostError turns a filesystem error into a browse error with a code the
// phone can act on.
func hostError(err error) error {
	if err == nil {
		return nil
	}
	code := models.BrowseErrIO
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code = models.BrowseErrNotFound
	case errors.Is(err, fs.ErrExist):
		code = models.BrowseErrExists
	case errors.Is(err, fs.ErrPermission):
		code = models.BrowseErrDenied
	case errors.Is(err, syscall.ENOTDIR):
		code = models.BrowseErrNotDir
	case errors.Is(err, syscall.EISDIR):
		code = models.BrowseErrIsDir
	case errors.Is(err, syscall.ENOTEMPTY):
		code = models.BrowseErrNotEmpty
	case errors.Is(err, syscall.EROFS):
		code = models.BrowseErrReadOnly
	case errors.Is(err, syscall.EXDEV):
		code = models.BrowseErrCrossFolder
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
