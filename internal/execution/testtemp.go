package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"sync"

	"github.com/sivchari/gomu/internal/tempdir"
)

// maxTestTemp bounds the path of the temporary directory of a test process. A
// test may listen on a unix socket in it, whose whole path holds 104 bytes on
// macOS and 108 on Linux.
const maxTestTemp = 64

// darwinUserTemp matches the temporary directory macOS gives each user.
var darwinUserTemp = regexp.MustCompile(`^/var/folders/[^/]+/[^/]+/T/?$`)

// testTempParent returns where the temporary directories of test processes are
// made: os.TempDir(), except that the one of macOS takes 48 bytes of a socket
// path already, so /tmp, which is shorter, stands in for it.
func testTempParent() string {
	if dir := os.TempDir(); !darwinUserTemp.MatchString(dir) {
		return dir
	}

	return "/tmp"
}

// testTemp gives each test process a temporary directory of its own, so that
// what it does not remove, as one that is killed cannot, goes with the run.
type testTemp struct {
	mu   sync.Mutex
	root *tempdir.Dir
	made int
}

// env returns the variables that give a test process a new temporary directory,
// and what removes it. Where none can be made, the process keeps the user's and
// env returns nil.
func (t *testTemp) env() (env []string, remove func()) {
	keep := func() {}

	if t == nil {
		return nil, keep
	}

	dir := t.next()
	if dir == "" || os.Mkdir(dir, 0o700) != nil {
		return nil, keep
	}

	if runtime.GOOS == "windows" {
		env = []string{"TMP=" + dir, "TEMP=" + dir}
	} else {
		env = []string{"TMPDIR=" + dir}
	}

	return env, func() { _ = tempdir.RemoveAll(dir) }
}

// next returns the path of the next directory, or "" if there is to be none.
func (t *testTemp) next() string {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.root == nil {
		parent := testTempParent()
		// A relative one means another directory to each package.
		if !filepath.IsAbs(parent) {
			return ""
		}

		root, err := tempdir.New(parent, "gomu-t")
		if err != nil {
			return ""
		}

		// What is made in /tmp of macOS has its group, not the user's, which
		// a test that looks at the owner of its files would see.
		_ = os.Chown(root.Path, -1, os.Getegid())
		t.root = root
	}

	t.made++

	dir := filepath.Join(t.root.Path, strconv.Itoa(t.made))
	if len(dir) > maxTestTemp {
		return ""
	}

	return dir
}

// dirs returns the directory the temporary directories are made in, by each of
// its names, or none before there is one.
func (t *testTemp) dirs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.root == nil {
		return nil
	}

	// /tmp of macOS is a link, which a test may have followed.
	if resolved, err := filepath.EvalSymlinks(t.root.Path); err == nil && resolved != t.root.Path {
		return []string{t.root.Path, resolved}
	}

	return []string{t.root.Path}
}

// remove removes what the processes left.
func (t *testTemp) remove() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.root == nil {
		return nil
	}

	root := t.root
	t.root = nil

	if err := root.Remove(); err != nil {
		return fmt.Errorf("failed to remove the temporary directories of the tests: %w", err)
	}

	return nil
}
