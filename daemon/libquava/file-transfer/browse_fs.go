// Browsing: mounting the folders a phone shares as a FUSE folder on
// this computer, so they show up in any file manager or terminal. Every
// filesystem call becomes one browse request on the phone's session (see
// protocol.MessageFTFileOp); nothing is cached here beyond the kernel's own
// short attribute and entry caches.

package filetransfer

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"libquava/models"
	"libquava/protocol"
)

// BrowseClient is the phone end, satisfied by *session.Session.
type BrowseClient interface {
	BrowseRoots(ctx context.Context) ([]models.BrowseEntry, error)
	BrowseList(ctx context.Context, path string) ([]models.BrowseEntry, error)
	BrowseStat(ctx context.Context, path string) (models.BrowseEntry, error)
	BrowseOpen(ctx context.Context, path, mode string) (uint64, error)
	BrowseCreate(ctx context.Context, path string) (uint64, error)
	BrowseRead(ctx context.Context, handle uint64, offset int64, length int) ([]byte, error)
	BrowseWrite(ctx context.Context, handle uint64, offset int64, data []byte) (int, error)
	BrowseClose(ctx context.Context, handle uint64) error
	BrowseMkdir(ctx context.Context, path string) error
	BrowseDelete(ctx context.Context, path string) error
	BrowseRename(ctx context.Context, path, target string) error
	BrowseTruncate(ctx context.Context, path string, size int64) error
}

// browseCacheTimeout is how long the kernel may trust a name or size before
// asking again. Short, because the phone's own apps change files too.
const browseCacheTimeout = time.Second

// browseReadParallelism is how many chunk reads one kernel read fans out to.
const browseReadParallelism = 4

type browseFS struct {
	client BrowseClient
	uid    uint32
	gid    uint32
}

// node is one file or folder. Its path is not stored: go-fuse keeps the
// tree, so the path is always where the node is now, even after a rename.
type browseNode struct {
	fs.Inode
	pfs *browseFS
}

var (
	_ fs.NodeLookuper  = (*browseNode)(nil)
	_ fs.NodeGetattrer = (*browseNode)(nil)
	_ fs.NodeSetattrer = (*browseNode)(nil)
	_ fs.NodeReaddirer = (*browseNode)(nil)
	_ fs.NodeOpener    = (*browseNode)(nil)
	_ fs.NodeCreater   = (*browseNode)(nil)
	_ fs.NodeMkdirer   = (*browseNode)(nil)
	_ fs.NodeUnlinker  = (*browseNode)(nil)
	_ fs.NodeRmdirer   = (*browseNode)(nil)
	_ fs.NodeRenamer   = (*browseNode)(nil)
)

// phonePath is the node's path in the phone's namespace: "/<root>/...".
func (n *browseNode) phonePath() string {
	return "/" + n.Path(nil)
}

func (n *browseNode) childPath(name string) string {
	if n.IsRoot() {
		return "/" + name
	}
	return n.phonePath() + "/" + name
}

func (n *browseNode) newChild(ctx context.Context, entry models.BrowseEntry, out *fuse.EntryOut) *fs.Inode {
	n.pfs.fill(entry, &out.Attr)
	out.SetEntryTimeout(browseCacheTimeout)
	out.SetAttrTimeout(browseCacheTimeout)
	mode := uint32(fuse.S_IFREG)
	if entry.Dir {
		mode = fuse.S_IFDIR
	}
	return n.NewInode(ctx, &browseNode{pfs: n.pfs}, fs.StableAttr{Mode: mode})
}

func (p *browseFS) fill(entry models.BrowseEntry, attr *fuse.Attr) {
	switch {
	case entry.Dir && entry.Writable:
		attr.Mode = fuse.S_IFDIR | 0o755
	case entry.Dir:
		attr.Mode = fuse.S_IFDIR | 0o555
	case entry.Writable:
		attr.Mode = fuse.S_IFREG | 0o644
	default:
		attr.Mode = fuse.S_IFREG | 0o444
	}
	if !entry.Dir {
		attr.Size = uint64(entry.Size)
		attr.Blocks = (attr.Size + 511) / 512
	}
	if !entry.Modified.IsZero() {
		attr.SetTimes(nil, &entry.Modified, &entry.Modified)
	}
	attr.Owner = fuse.Owner{Uid: p.uid, Gid: p.gid}
	attr.Nlink = 1
}

func (n *browseNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	entry, err := n.pfs.client.BrowseStat(ctx, n.childPath(name))
	if err != nil {
		return nil, browseErrno(err)
	}
	return n.newChild(ctx, entry, out), 0
}

func (n *browseNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if n.IsRoot() {
		out.Mode = fuse.S_IFDIR | 0o555
		out.Owner = fuse.Owner{Uid: n.pfs.uid, Gid: n.pfs.gid}
		out.SetTimeout(browseCacheTimeout)
		return 0
	}
	entry, err := n.pfs.client.BrowseStat(ctx, n.phonePath())
	if err != nil {
		return browseErrno(err)
	}
	n.pfs.fill(entry, &out.Attr)
	out.SetTimeout(browseCacheTimeout)
	return 0
}

// Setattr handles truncation. Mode, owner and time changes are accepted and
// ignored: the phone's storage has no such bits, and refusing them breaks
// ordinary copies (cp -p, file managers keeping timestamps).
func (n *browseNode) Setattr(ctx context.Context, _ fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if n.IsRoot() {
		return syscall.EROFS
	}
	if size, ok := in.GetSize(); ok {
		if err := n.pfs.client.BrowseTruncate(ctx, n.phonePath(), int64(size)); err != nil {
			return browseErrno(err)
		}
	}
	return n.Getattr(ctx, nil, out)
}

func (n *browseNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	var (
		entries []models.BrowseEntry
		err     error
	)
	if n.IsRoot() {
		entries, err = n.pfs.client.BrowseRoots(ctx)
	} else {
		entries, err = n.pfs.client.BrowseList(ctx, n.phonePath())
	}
	if err != nil {
		return nil, browseErrno(err)
	}
	list := make([]fuse.DirEntry, 0, len(entries))
	for _, entry := range entries {
		mode := uint32(fuse.S_IFREG)
		if entry.Dir {
			mode = fuse.S_IFDIR
		}
		list = append(list, fuse.DirEntry{Name: entry.Name, Mode: mode})
	}
	return fs.NewListDirStream(list), 0
}

func (n *browseNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	mode := "r"
	if flags&syscall.O_ACCMODE != syscall.O_RDONLY {
		mode = "rw"
		if flags&syscall.O_TRUNC != 0 {
			mode = "rwt"
		}
	}
	handle, err := n.pfs.client.BrowseOpen(ctx, n.phonePath(), mode)
	if err != nil {
		return nil, 0, browseErrno(err)
	}
	return &browseFile{client: n.pfs.client, handle: handle}, 0, 0
}

func (n *browseNode) Create(ctx context.Context, name string, _ uint32, _ uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if n.IsRoot() {
		return nil, nil, 0, syscall.EROFS // only the phone decides what it shares
	}
	path := n.childPath(name)
	handle, err := n.pfs.client.BrowseCreate(ctx, path)
	if err != nil {
		return nil, nil, 0, browseErrno(err)
	}
	entry, err := n.pfs.client.BrowseStat(ctx, path)
	if err != nil {
		entry = models.BrowseEntry{Name: name, Writable: true, Modified: time.Now()}
	}
	return n.newChild(ctx, entry, out), &browseFile{client: n.pfs.client, handle: handle}, 0, 0
}

func (n *browseNode) Mkdir(ctx context.Context, name string, _ uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.IsRoot() {
		return nil, syscall.EROFS
	}
	path := n.childPath(name)
	if err := n.pfs.client.BrowseMkdir(ctx, path); err != nil {
		return nil, browseErrno(err)
	}
	entry, err := n.pfs.client.BrowseStat(ctx, path)
	if err != nil {
		entry = models.BrowseEntry{Name: name, Dir: true, Writable: true, Modified: time.Now()}
	}
	return n.newChild(ctx, entry, out), 0
}

func (n *browseNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if n.IsRoot() {
		return syscall.EROFS
	}
	return browseErrno(n.pfs.client.BrowseDelete(ctx, n.childPath(name)))
}

func (n *browseNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if n.IsRoot() {
		return syscall.EROFS
	}
	return browseErrno(n.pfs.client.BrowseDelete(ctx, n.childPath(name)))
}

func (n *browseNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	target, ok := newParent.(*browseNode)
	if !ok || n.IsRoot() || target.IsRoot() {
		return syscall.EROFS
	}
	const renameNoReplace, renameExchange = 1, 2
	if flags&renameExchange != 0 {
		return syscall.ENOTSUP
	}
	// The protocol's rename always replaces, and checking the target first
	// would race the phone creating it. EINVAL is how rename(2) says the
	// filesystem doesn't support a flag; callers like mv then fall back.
	if flags&renameNoReplace != 0 {
		return syscall.EINVAL
	}
	return browseErrno(n.pfs.client.BrowseRename(ctx, n.childPath(name), target.childPath(newName)))
}

// file is one open handle on the phone.
type browseFile struct {
	client BrowseClient
	handle uint64
	once   sync.Once
}

var (
	_ fs.FileReader   = (*browseFile)(nil)
	_ fs.FileWriter   = (*browseFile)(nil)
	_ fs.FileReleaser = (*browseFile)(nil)
	_ fs.FileFlusher  = (*browseFile)(nil)
)

// Read fans a kernel read (up to 128 KiB) out into chunk-sized requests,
// a few at a time, and stops at the first short chunk: the end of the file.
func (f *browseFile) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	chunks := (len(dest) + protocol.BrowseChunkSize - 1) / protocol.BrowseChunkSize
	results := make([][]byte, chunks)
	errs := make([]error, chunks)

	var wg sync.WaitGroup
	slots := make(chan struct{}, browseReadParallelism)
	for i := 0; i < chunks; i++ {
		start := i * protocol.BrowseChunkSize
		length := min(protocol.BrowseChunkSize, len(dest)-start)
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			results[i], errs[i] = f.client.BrowseRead(ctx, f.handle, off+int64(start), length)
		}()
	}
	wg.Wait()

	n := 0
	for i := range results {
		if errs[i] != nil {
			if n > 0 {
				break // what came before the failure is still good
			}
			return nil, browseErrno(errs[i])
		}
		n += copy(dest[n:], results[i])
		if len(results[i]) < min(protocol.BrowseChunkSize, len(dest)-i*protocol.BrowseChunkSize) {
			break
		}
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (f *browseFile) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	written := 0
	for written < len(data) {
		chunk := data[written:min(written+protocol.BrowseChunkSize, len(data))]
		n, err := f.client.BrowseWrite(ctx, f.handle, off+int64(written), chunk)
		if err != nil {
			if written > 0 {
				break
			}
			return 0, browseErrno(err)
		}
		written += n
		if n < len(chunk) {
			break // the phone stopped short: report what it took
		}
	}
	return uint32(written), 0
}

func (f *browseFile) Flush(context.Context) syscall.Errno { return 0 }

func (f *browseFile) Release(context.Context) syscall.Errno {
	f.once.Do(func() {
		// The handle must go even if whoever closed the file has moved on.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = f.client.BrowseClose(ctx, f.handle)
	})
	return 0
}

// errno turns a browse failure into what the kernel should report.
func browseErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	var browseErr *models.BrowseError
	if errors.As(err, &browseErr) {
		switch browseErr.Code {
		case models.BrowseErrNotFound:
			return syscall.ENOENT
		case models.BrowseErrExists:
			return syscall.EEXIST
		case models.BrowseErrNotDir:
			return syscall.ENOTDIR
		case models.BrowseErrIsDir:
			return syscall.EISDIR
		case models.BrowseErrNotEmpty:
			return syscall.ENOTEMPTY
		case models.BrowseErrDenied:
			return syscall.EACCES
		case models.BrowseErrReadOnly:
			return syscall.EROFS
		case models.BrowseErrCrossFolder:
			return syscall.EXDEV // mv falls back to copy and delete
		case models.BrowseErrUnsupported:
			return syscall.ENOTSUP
		case models.BrowseErrBusy:
			return syscall.EAGAIN
		}
		return syscall.EIO
	}
	if errors.Is(err, context.Canceled) {
		return syscall.EINTR
	}
	return syscall.EIO
}

// sanitizePhoneName makes a phone's name safe as one path component.
func sanitizePhoneName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == 0 || r < 0x20 {
			return '-'
		}
		return r
	}, strings.TrimSpace(name))
	name = strings.TrimLeft(name, ".")
	if name == "" {
		return "Phone"
	}
	return name
}

func browseOwner() (uint32, uint32) {
	return uint32(os.Getuid()), uint32(os.Getgid())
}
