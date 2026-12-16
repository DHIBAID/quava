package filetransfer

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"libquava/protocol"
)

// PhoneMount is one phone's shared folders, mounted.
type PhoneMount struct {
	Dir    string
	server *fuse.Server
	// created is set when Quava made Dir, so only then is it removed again;
	// a folder the user made stays.
	created bool
}

// MountDir is where a phone with this name is mounted inside parent (by
// default ~/Phones; see config.PhoneMountDir).
func MountDir(parent, phoneName string) (string, error) {
	if !filepath.IsAbs(parent) {
		return "", fmt.Errorf("filetransfer: mount folder %q is not an absolute path", parent)
	}
	return filepath.Join(parent, sanitizePhoneName(phoneName)), nil
}

// CheckMountParent makes sure phones can be mounted inside dir: it exists,
// or can be made, and this user can create folders in it.
func CheckMountParent(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("can't create %s: %w%s", dir, errors.Unwrap(err), ownHint(dir))
	}
	probe, err := os.MkdirTemp(dir, ".quava-check-")
	if err != nil {
		return fmt.Errorf("can't create folders in %s%s", dir, ownHint(dir))
	}
	return os.Remove(probe)
}

// ownHint says how to hand a system folder to this user, which quavad -
// running unprivileged - can't do itself.
func ownHint(dir string) string {
	return fmt.Sprintf("; to use it, run: sudo mkdir -p %q && sudo chown \"$USER\" %q", dir, dir)
}

// MountPhone mounts the phone's shared folders at dir, creating it. A dir
// left mounted by a daemon that crashed is cleared first; a dir holding
// files of the user's own is refused rather than hidden under the mount.
func MountPhone(dir, phoneName string, client BrowseClient) (*PhoneMount, error) {
	clearStaleMount(dir)
	_, statErr := os.Lstat(dir)
	created := errors.Is(statErr, iofs.ErrNotExist)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("filetransfer: create %s: %w", dir, err)
	}
	if entries, err := os.ReadDir(dir); err != nil {
		return nil, fmt.Errorf("filetransfer: read %s: %w", dir, err)
	} else if len(entries) > 0 {
		return nil, fmt.Errorf("filetransfer: %s is not empty; not mounting over it", dir)
	}

	uid, gid := browseOwner()
	timeout := browseCacheTimeout
	root := &browseNode{pfs: &browseFS{client: client, uid: uid, gid: gid}}
	server, err := fs.Mount(dir, root, &fs.Options{
		EntryTimeout:    &timeout,
		AttrTimeout:     &timeout,
		NegativeTimeout: &timeout,
		UID:             uid,
		GID:             gid,
		MountOptions: fuse.MountOptions{
			FsName:        "quava",
			Name:          "quava",
			MaxWrite:      protocol.BrowseChunkSize,
			DisableXAttrs: true,
			// Many files are listed and opened at once by file managers
			// making thumbnails; each waits on the phone, not on CPU.
			MaxBackground: 32,
		},
	})
	if err != nil {
		if created {
			_ = os.Remove(dir)
		}
		return nil, fmt.Errorf("filetransfer: mount %s: %w", dir, err)
	}
	log.Printf("filetransfer: mounted %s at %s", phoneName, dir)
	return &PhoneMount{Dir: dir, server: server, created: created}, nil
}

// unmountTimeout bounds each way of unmounting: the normal one, then each
// lazy fallback.
const unmountTimeout = 5 * time.Second

// Unmount takes the folder away. If something still has a file open in it,
// it is detached lazily, the way a pulled USB stick would be. An error means
// the folder is still mounted, and Unmount can be tried again.
func (m *PhoneMount) Unmount() error {
	if m == nil {
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- m.server.Unmount() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(unmountTimeout):
		err = errors.New("timed out")
	}
	if err != nil {
		if lazyErr := lazyUnmount(m.Dir); lazyErr != nil {
			return fmt.Errorf("filetransfer: unmount %s: %v; %w", m.Dir, err, lazyErr)
		}
	}
	if m.created {
		_ = os.Remove(m.Dir)
	}
	log.Printf("filetransfer: unmounted %s", m.Dir)
	return nil
}

// clearStaleMount unmounts dir if a previous daemon left it mounted: stat on a
// dead FUSE mount fails with ENOTCONN.
func clearStaleMount(dir string) {
	if _, err := os.Stat(dir); err != nil && errors.Is(err, syscall.ENOTCONN) {
		log.Printf("filetransfer: clearing a stale mount at %s", dir)
		if err := lazyUnmount(dir); err != nil {
			log.Printf("filetransfer: %v", err)
		}
	}
}

// lazyUnmount detaches dir with fusermount, each attempt bounded so a stuck
// helper can't hang the caller.
func lazyUnmount(dir string) error {
	var errs []error
	for _, tool := range []string{"fusermount3", "fusermount"} {
		ctx, cancel := context.WithTimeout(context.Background(), unmountTimeout)
		err := exec.CommandContext(ctx, tool, "-uz", dir).Run()
		cancel()
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", tool, err))
	}
	return fmt.Errorf("could not unmount %s: %w", dir, errors.Join(errs...))
}
