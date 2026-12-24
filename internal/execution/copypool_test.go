package execution

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/sivchari/gomu/internal/workspace"
)

// failingPool is a pool of a tree of one file whose first failures copies fail
// with err, and copies counts how often it copies.
func failingPool(t *testing.T, failures int, err error) (pool *copyPool, copies *int) {
	t.Helper()

	root := t.TempDir()
	if werr := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o600); werr != nil {
		t.Fatal(werr)
	}

	copies = new(int)

	return &copyPool{root: root, base: t.TempDir(), copy: func(src, dir, skip string) (*workspace.Tree, error) {
		*copies++
		if *copies > failures {
			return workspace.Copy(src, dir, skip)
		}

		// A copy that fails leaves what it has made so far.
		if merr := os.MkdirAll(dir, 0o750); merr != nil {
			return nil, fmt.Errorf("partial copy: %w", merr)
		}

		return nil, err
	}}, copies
}

func TestCopyPool_CopiesAgainWhileTheSourceChanges(t *testing.T) {
	pool, copies := failingPool(t, 2, fmt.Errorf("a test removed its file: %w", workspace.ErrChanged))

	tree, err := pool.take()
	if err != nil {
		t.Fatalf("take() = %v, want the third copy", err)
	}

	if *copies != 3 {
		t.Errorf("%d copies, want 3", *copies)
	}

	if _, err := os.Stat(filepath.Join(tree.Dir(), "a.go")); err != nil {
		t.Error(err)
	}
}

func TestCopyPool_DoesNotKeepTheFailureOfASourceThatKeptChanging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool, copies := failingPool(t, copyAttempts, fmt.Errorf("a test writes: %w", workspace.ErrChanged))
		if _, err := pool.take(); !errors.Is(err, workspace.ErrChanged) {
			t.Fatalf("take() = %v, want ErrChanged", err)
		}

		if *copies != copyAttempts {
			t.Errorf("%d copies, want %d", *copies, copyAttempts)
		}

		if left, err := os.ReadDir(pool.base); err != nil || len(left) != 0 {
			t.Errorf("%d partial copies left, %v", len(left), err)
		}

		if _, err := pool.take(); err != nil {
			t.Errorf("take() = %v once the source holds still", err)
		}
	})
}

func TestCopyPool_KeepsTheFailureOfACopyThatCannotBeMade(t *testing.T) {
	full := errors.New("no space left on device")
	pool, copies := failingPool(t, 1, full)

	for range 2 {
		if _, err := pool.take(); !errors.Is(err, full) {
			t.Fatalf("take() = %v, want %v", err, full)
		}
	}

	if *copies != 1 {
		t.Errorf("%d copies, want 1", *copies)
	}
}
