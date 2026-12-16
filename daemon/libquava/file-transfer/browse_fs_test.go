package filetransfer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"libquava/models"
)

// fakePhone is an in-memory phone sharing two folders, "Camera" (writable)
// and "Docs" (read-only), speaking the same BrowseClient interface the session does.
type fakePhone struct {
	mu      sync.Mutex
	files   map[string][]byte // "/Camera/a.jpg"
	dirs    map[string]bool   // "/Camera", "/Camera/sub"
	handles map[uint64]string
	next    uint64
}

func newFakePhone() *fakePhone {
	return &fakePhone{
		files: map[string][]byte{
			"/Camera/a.jpg":   bytes.Repeat([]byte("x"), 100_000), // several chunks
			"/Docs/readme.md": []byte("hello"),
		},
		dirs:    map[string]bool{"/Camera": true, "/Docs": true},
		handles: map[uint64]string{},
	}
}

func notFound() error { return &models.BrowseError{Code: models.BrowseErrNotFound} }

func (f *fakePhone) writable(p string) bool { return strings.HasPrefix(p, "/Camera") }

func (f *fakePhone) entry(p string) (models.BrowseEntry, bool) {
	name := path.Base(p)
	if f.dirs[p] {
		return models.BrowseEntry{Name: name, Dir: true, Writable: f.writable(p), Modified: time.Unix(1, 0)}, true
	}
	if data, ok := f.files[p]; ok {
		return models.BrowseEntry{Name: name, Size: int64(len(data)), Writable: f.writable(p), Modified: time.Unix(1, 0)}, true
	}
	return models.BrowseEntry{}, false
}

func (f *fakePhone) BrowseRoots(context.Context) ([]models.BrowseEntry, error) {
	return f.BrowseList(context.Background(), "/")
}

func (f *fakePhone) BrowseList(_ context.Context, dir string) ([]models.BrowseEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if dir != "/" && !f.dirs[dir] {
		return nil, notFound()
	}
	var out []models.BrowseEntry
	add := func(p string) {
		if path.Dir(p) == dir {
			e, _ := f.entry(p)
			out = append(out, e)
		}
	}
	for p := range f.dirs {
		add(p)
	}
	for p := range f.files {
		add(p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakePhone) BrowseStat(_ context.Context, p string) (models.BrowseEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e, ok := f.entry(p); ok {
		return e, nil
	}
	return models.BrowseEntry{}, notFound()
}

func (f *fakePhone) BrowseOpen(_ context.Context, p, mode string) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.files[p]; !ok {
		return 0, notFound()
	}
	if mode != "r" && !f.writable(p) {
		return 0, &models.BrowseError{Code: models.BrowseErrReadOnly}
	}
	if mode == "rwt" {
		f.files[p] = nil
	}
	f.next++
	f.handles[f.next] = p
	return f.next, nil
}

func (f *fakePhone) BrowseCreate(_ context.Context, p string) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.writable(p) {
		return 0, &models.BrowseError{Code: models.BrowseErrReadOnly}
	}
	f.files[p] = nil
	f.next++
	f.handles[f.next] = p
	return f.next, nil
}

func (f *fakePhone) BrowseRead(_ context.Context, h uint64, off int64, n int) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := f.files[f.handles[h]]
	if off >= int64(len(data)) {
		return nil, nil
	}
	end := min(int(off)+n, len(data))
	return append([]byte(nil), data[off:end]...), nil
}

func (f *fakePhone) BrowseWrite(_ context.Context, h uint64, off int64, chunk []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.handles[h]
	data := f.files[p]
	if need := int(off) + len(chunk); need > len(data) {
		data = append(data, make([]byte, need-len(data))...)
	}
	copy(data[off:], chunk)
	f.files[p] = data
	return len(chunk), nil
}

func (f *fakePhone) BrowseClose(_ context.Context, h uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.handles, h)
	return nil
}

func (f *fakePhone) BrowseMkdir(_ context.Context, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dirs[p] = true
	return nil
}

func (f *fakePhone) BrowseDelete(_ context.Context, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dirs[p] {
		for q := range f.files {
			if path.Dir(q) == p {
				return &models.BrowseError{Code: models.BrowseErrNotEmpty}
			}
		}
		delete(f.dirs, p)
		return nil
	}
	if _, ok := f.files[p]; !ok {
		return notFound()
	}
	delete(f.files, p)
	return nil
}

func (f *fakePhone) BrowseRename(_ context.Context, from, to string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Split(from, "/")[1] != strings.Split(to, "/")[1] {
		return &models.BrowseError{Code: models.BrowseErrCrossFolder}
	}
	data, ok := f.files[from]
	if !ok {
		return notFound()
	}
	delete(f.files, from)
	f.files[to] = data
	return nil
}

func (f *fakePhone) BrowseTruncate(_ context.Context, p string, size int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := f.files[p]
	if int64(len(data)) > size {
		data = data[:size]
	} else {
		data = append(data, make([]byte, size-int64(len(data)))...)
	}
	f.files[p] = data
	return nil
}

func TestMountedPhone(t *testing.T) {
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("no /dev/fuse")
	}
	phone := newFakePhone()
	dir := filepath.Join(t.TempDir(), "phone")
	mount, err := MountPhone(dir, "Test phone", phone)
	if err != nil {
		t.Skipf("cannot mount here: %v", err)
	}
	defer mount.Unmount()

	roots, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 || roots[0].Name() != "Camera" || roots[1].Name() != "Docs" {
		t.Fatalf("roots = %v", roots)
	}

	// A read larger than one chunk comes back whole.
	data, err := os.ReadFile(filepath.Join(dir, "Camera", "a.jpg"))
	if err != nil || len(data) != 100_000 {
		t.Fatalf("read a.jpg: %d bytes, %v", len(data), err)
	}

	// Writing a new file, also larger than one chunk.
	want := bytes.Repeat([]byte("0123456789"), 7_000)
	if err := os.WriteFile(filepath.Join(dir, "Camera", "new.bin"), want, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := phone.files["/Camera/new.bin"]; !bytes.Equal(got, want) {
		t.Fatalf("phone got %d bytes, want %d", len(got), len(want))
	}

	if err := os.Mkdir(filepath.Join(dir, "Camera", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "Camera", "new.bin"), filepath.Join(dir, "Camera", "sub", "moved.bin")); err != nil {
		t.Fatal(err)
	}
	if _, ok := phone.files["/Camera/sub/moved.bin"]; !ok {
		t.Fatal("rename did not reach the phone")
	}

	if err := os.Truncate(filepath.Join(dir, "Camera", "sub", "moved.bin"), 10); err != nil {
		t.Fatal(err)
	}
	if n := len(phone.files["/Camera/sub/moved.bin"]); n != 10 {
		t.Fatalf("truncate left %d bytes", n)
	}

	if err := os.Remove(filepath.Join(dir, "Camera", "sub")); !errors.Is(err, syscall.ENOTEMPTY) {
		t.Fatalf("removing a non-empty folder: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "Camera", "sub", "moved.bin")); err != nil {
		t.Fatal(err)
	}

	// The phone's refusals arrive as the right errors.
	if err := os.WriteFile(filepath.Join(dir, "Docs", "nope.txt"), []byte("x"), 0o644); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("writing into a read-only folder: %v", err)
	}
	if err := os.Rename(filepath.Join(dir, "Camera", "a.jpg"), filepath.Join(dir, "Docs", "a.jpg")); !errors.Is(err, syscall.EXDEV) {
		t.Fatalf("renaming across folders: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Camera", "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat of a missing file: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "NewRoot"), 0o755); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("making a folder at the top: %v", err)
	}
}
