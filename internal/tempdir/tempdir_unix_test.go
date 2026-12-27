//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package tempdir

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// left returns a directory in parent as a gomu that is gone left it long ago.
func left(t *testing.T, parent string) string {
	t.Helper()

	path := filepath.Join(parent, "gomu_overlay_999999999_1")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	age(t, path)

	return path
}

func age(t *testing.T, path string) {
	t.Helper()

	past := time.Now().Add(-2 * abandoned)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
}

// Not parallel: it changes who this process takes itself to be.
func TestSweep_LeavesWhatAnotherUserOwns(t *testing.T) {
	parent := t.TempDir()
	path := left(t, parent)

	self := euid

	t.Cleanup(func() { euid = self })

	euid = func() int { return self() + 1 }

	Sweep(parent)

	if !exists(t, path) {
		t.Fatal("removed the directory of another user")
	}

	euid = self

	Sweep(parent)

	if exists(t, path) {
		t.Errorf("%s of this user stayed", path)
	}
}

func TestSweep_DoesNotFollowALinkForTheLock(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	path := left(t, parent)

	// Followed, it would pass for the lock of a process that is gone.
	target := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(target, []byte("held\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(target, filepath.Join(path, lockName)); err != nil {
		t.Fatal(err)
	}

	age(t, path)
	Sweep(parent)

	if !exists(t, path) {
		t.Errorf("%s was removed on the word of what its link leads to", path)
	}
}
