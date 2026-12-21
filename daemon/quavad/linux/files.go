//go:build linux

package linux

import (
	quavaft "libquava/file-transfer"
	lq "libquava/models"
	"quavad/common"
)

// fuseMounter mounts phones with FUSE.
type fuseMounter struct{}

func (fuseMounter) MountDir(parent, phoneName string) (string, error) {
	return quavaft.MountDir(parent, phoneName)
}

func (fuseMounter) CheckParent(dir string) error { return quavaft.CheckMountParent(dir) }

func (fuseMounter) Mount(dir, phoneName string, files *quavaft.Lane) (common.Mount, error) {
	mount, err := quavaft.MountPhone(dir, phoneName, files)
	if err != nil {
		return nil, err
	}
	return phoneMount{mount}, nil
}

type phoneMount struct{ mount *quavaft.PhoneMount }

func (m phoneMount) Dir() string    { return m.mount.Dir }
func (m phoneMount) Unmount() error { return m.mount.Unmount() }

// hostFiles is this computer's file system, for the phone's explorer.
type hostFiles struct{}

func (hostFiles) Roots() []lq.BrowseEntry                    { return quavaft.HostRoots() }
func (hostFiles) List(path string) ([]lq.BrowseEntry, error) { return quavaft.HostList(path) }
func (hostFiles) Stat(path string) (lq.BrowseEntry, error)   { return quavaft.HostStat(path) }
func (hostFiles) Mkdir(path string) error                    { return quavaft.HostMkdir(path) }
func (hostFiles) Delete(path string, recursive bool) error {
	return quavaft.HostDelete(path, recursive)
}
func (hostFiles) Rename(path, target string) error      { return quavaft.HostRename(path, target) }
func (hostFiles) File(path string) (string, error)      { return quavaft.HostFile(path) }
func (hostFiles) Directory(path string) (string, error) { return quavaft.HostDirectory(path) }
