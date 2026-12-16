package filetransfer

import (
	"errors"
	"fmt"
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
		_ = os.Remove(dir)
		return nil, fmt.Errorf("filetransfer: mount %s: %w", dir, err)
	}
	log.Printf("filetransfer: mounted %s at %s", phoneName, dir)
	return &PhoneMount{Dir: dir, server: server}, nil
}

// Unmount takes the folder away. If something still has a file open in it,
// it is detached lazily, the way a pulled USB stick would be.
func (m *PhoneMount) Unmount() {
	if m == nil {
		return
	}
	done := make(chan error, 1)
	go func() { done <- m.server.Unmount() }()
	select {
	case err := <-done:
		if err != nil {
			lazyUnmount(m.Dir)
		}
	case <-time.After(5 * time.Second):
		lazyUnmount(m.Dir)
	}
	_ = os.Remove(m.Dir)
	log.Printf("filetransfer: unmounted %s", m.Dir)
}

// clearStaleMount unmounts dir if a previous daemon left it mounted: stat on a
// dead FUSE mount fails with ENOTCONN.
func clearStaleMount(dir string) {
	if _, err := os.Stat(dir); err != nil && errors.Is(err, syscall.ENOTCONN) {
		log.Printf("filetransfer: clearing a stale mount at %s", dir)
		lazyUnmount(dir)
	}
}

func lazyUnmount(dir string) {
	for _, tool := range []string{"fusermount3", "fusermount"} {
		if err := exec.Command(tool, "-uz", dir).Run(); err == nil {
			return
		}
	}
	log.Printf("filetransfer: could not unmount %s", dir)
}
