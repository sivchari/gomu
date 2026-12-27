// Package tempdir makes the temporary directories of gomu, which go away even
// when the gomu that made them was killed: each is held by a lock while in use,
// and Sweep removes those nobody holds.
package tempdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// lockName is the file in a directory whose lock says that it is in use. It has
// content once it is locked, so an empty one says nothing.
const lockName = "gomu.lock"

// abandoned is how long a directory with no lock to ask, which an earlier gomu
// made, has to be unchanged to be removed: the process that made it may run
// where it cannot be seen, on another host or in another container.
const abandoned = 24 * time.Hour

// named matches the directories of gomu: those of an engine, with the pid of
// its process, of git diffs and of test processes.
var named = regexp.MustCompile(`^gomu(?:_overlay_(\d+)_|-diff-|-t)\d+$`)

// Dir is a directory held by this process.
type Dir struct {
	Path string
	lock *os.File
}

// New is os.MkdirTemp for a directory that is held until Remove. The name it
// gives has to be one that Sweep knows.
func New(parent, pattern string) (*Dir, error) {
	path, err := os.MkdirTemp(parent, pattern)
	if err != nil {
		return nil, fmt.Errorf("tempdir: %w", err)
	}

	// Where the file system has no locks, Sweep goes by age and process.
	lock, _ := hold(filepath.Join(path, lockName))

	return &Dir{Path: path, lock: lock}, nil
}

// Remove removes the directory with everything in it.
func (d *Dir) Remove() error {
	if d.lock != nil {
		_ = d.lock.Close()
	}

	return RemoveAll(d.Path)
}

// RemoveAll is os.RemoveAll that also removes what is in directories that are
// not writable, as tests may leave them.
func RemoveAll(path string) error {
	err := os.RemoveAll(path)
	if err != nil {
		// Through os.Root, a chmod cannot follow a link that is put in place
		// meanwhile out of the directory.
		if root, openErr := os.OpenRoot(path); openErr == nil {
			_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, _ error) error {
				if d != nil && d.IsDir() {
					_ = root.Chmod(p, 0o700)
				}

				return nil
			})
			_ = root.Close()
		}

		err = os.RemoveAll(path)
	}

	if err != nil {
		return fmt.Errorf("tempdir: %w", err)
	}

	return nil
}

// Sweep removes the directories in parent that a gomu of this user which no
// longer runs left. It never removes one that is held.
func Sweep(parent string) {
	// What cannot be read or removed stays; that is no reason to fail a run.
	entries, _ := os.ReadDir(parent)

	for _, e := range entries {
		m := named.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			continue
		}

		if path := filepath.Join(parent, e.Name()); unused(path, m[1]) {
			_ = RemoveAll(path)
		}
	}
}

// unused reports whether no process uses the directory at path, which the
// process pid made if its name says so.
func unused(path, pid string) bool {
	// Anyone may put a directory of any name into a shared /tmp, which a gomu
	// run as root must not remove.
	info, err := os.Lstat(path)
	if err != nil || !mine(info) {
		return false
	}

	lock, err := grab(filepath.Join(path, lockName))

	switch {
	case err == nil:
		defer func() { _ = lock.Close() }()

		if held, err := lock.Stat(); err == nil && held.Size() > 0 {
			return true
		}
	case !errors.Is(err, fs.ErrNotExist):
		// Held, a link, or not to be opened.
		return false
	}

	if time.Since(info.ModTime()) < abandoned {
		return false
	}

	n, err := strconv.Atoi(pid)

	return err != nil || !alive(n)
}
