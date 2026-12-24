// Package workspace keeps copies of a module for test processes to run in, so
// that what one writes into its source tree reaches neither the user's files
// nor another process.
//
// A copy is made with the clone of the file system where there is one
// (clonefile on macOS, FICLONE on Linux), and file by file otherwise. Version
// control and gomu's own directories are left out.
package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// maxEntries and maxBytes bound the tree that is copied: one copy is made
	// for each worker, and each is compared with its record after every run.
	maxEntries = 20_000
	maxBytes   = 1 << 30
)

// ErrChanged says that the source lost an entry while it was copied, so that
// the copy would not be the tree. Copying it again may work.
var ErrChanged = errors.New("workspace: the source changed while it was copied")

// errTooLarge says why a tree is not copied.
var errTooLarge = errors.New("the tree is too large to copy")

// skipped are the names that are left out of a copy.
var skipped = map[string]bool{".git": true, ".gomu": true, ".hg": true, ".svn": true}

// entry is one file, directory or symbolic link of a tree.
type entry struct {
	// path is relative to the root of the tree.
	path string
	// stamp is what of the entry's metadata a write changes.
	stamp stamp
	// link is the target of a symbolic link.
	link string
}

// Tree is a copy of a directory tree. It is not safe for concurrent use.
type Tree struct {
	src, dir string
	// entries are in the order of a walk, so a directory is before what it
	// holds.
	entries []entry
	known   map[string]bool
}

// Copy copies the tree at src to dir, which must not exist. A symbolic link
// that leads out of src keeps its target, and one that leads into src by an
// absolute path leads into the copy. The directory skip, if the tree holds it,
// is left out. When an entry goes away while the tree is copied, the copy
// fails with ErrChanged; what it made at dir is left for the caller to remove.
func Copy(src, dir, skip string) (*Tree, error) {
	return copyTree(src, dir, skip, func(string, bool) {})
}

// copyTree is Copy, and calls reached with each entry of src before it reads
// what it is, and again with stated set before it copies it.
func copyTree(src, dir, skip string, reached func(path string, stated bool)) (*Tree, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("workspace: create the copy: %w", err)
	}

	// A walk does not follow a root that is a link.
	if resolved, err := filepath.EvalSymlinks(src); err == nil {
		src = resolved
	}

	t := &Tree{src: src, dir: dir, known: map[string]bool{}}

	var size int64

	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			err = fmt.Errorf("walk %s: %w", path, err)
			if path == src {
				return err
			}

			return ifGone(err)
		}

		rel, err := filepath.Rel(src, path)
		if err != nil {
			return fmt.Errorf("walk %s: %w", path, err)
		}

		if rel != "." && (skipped[d.Name()] || path == skip) {
			if d.IsDir() {
				return filepath.SkipDir
			}

			return nil
		}

		reached(path, false)

		info, err := d.Info()
		if err != nil {
			return ifGone(fmt.Errorf("walk %s: %w", path, err))
		}

		if info.Mode().IsRegular() {
			size += info.Size()
		}

		if size > maxBytes || len(t.entries) >= maxEntries {
			return errTooLarge
		}

		reached(path, true)

		return ifGone(t.add(rel, info))
	})
	if err == nil {
		err = t.stillThere()
	}

	if err != nil {
		return nil, copyFailure(err)
	}

	for i := range t.entries {
		if err := t.record(i); err != nil {
			return nil, err
		}
	}

	return t, nil
}

// ifGone returns err as an ErrChanged when it says that something is gone.
func ifGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrChanged, err)
	}

	return err
}

// copyFailure returns err as Copy reports it.
func copyFailure(err error) error {
	// ErrChanged names the package already.
	if errors.Is(err, ErrChanged) {
		return err
	}

	return fmt.Errorf("workspace: %w", err)
}

// stillThere fails when the source no longer has an entry that was copied. A
// running test makes and removes files, which would stay in the copy.
func (t *Tree) stillThere() error {
	for i := range t.entries {
		if _, err := os.Lstat(filepath.Join(t.src, t.entries[i].path)); errors.Is(err, fs.ErrNotExist) {
			return ifGone(err)
		}
	}

	return nil
}

// add creates in the copy the entry rel of the source, described by info, and
// appends it to the entries. Entries that are no file, directory or link, such
// as sockets, are left out.
func (t *Tree) add(rel string, info fs.FileInfo) error {
	src, dst := filepath.Join(t.src, rel), filepath.Join(t.dir, rel)

	e := entry{path: rel, stamp: stamp{mode: info.Mode()}}

	switch mode := info.Mode(); {
	case mode.IsDir():
		if rel != "." {
			// The owner must be able to write what the walk puts in it.
			if err := os.Mkdir(dst, mode.Perm()|0o700); err != nil {
				return fmt.Errorf("workspace: %w", err)
			}
		}
	case mode.IsRegular():
		if err := copyFile(src, dst, info); err != nil {
			return err
		}
	case mode&fs.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return fmt.Errorf("workspace: %w", err)
		}

		e.link = t.retarget(rel, target)

		if err := os.Symlink(e.link, dst); err != nil {
			return fmt.Errorf("workspace: %w", err)
		}
	default:
		return nil
	}

	t.entries = append(t.entries, e)
	t.known[rel] = true

	return nil
}

// retarget returns the target of the link rel of the copy that stands for
// target, the one of the source.
func (t *Tree) retarget(rel, target string) string {
	at := target
	if !filepath.IsAbs(at) {
		at = filepath.Join(t.src, filepath.Dir(rel), target)
	}

	inside, err := filepath.Rel(t.src, at)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return at
	}

	if !filepath.IsAbs(target) {
		return target
	}

	relative, err := filepath.Rel(filepath.Dir(rel), inside)
	if err != nil {
		return filepath.Join(t.dir, inside)
	}

	return relative
}

// copyFile writes the regular file src to dst with its permissions and time.
func copyFile(src, dst string, info fs.FileInfo) error {
	if err := cloneFile(src, dst); err == nil {
		return nil
	}

	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}

	defer func() { _ = in.Close() }()

	// A clone that failed half way may have left the file.
	_ = os.Remove(dst)

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}

	_, err = io.Copy(out, in)
	// The mode given to OpenFile is cut by the umask.
	if err := errors.Join(err, out.Close(),
		os.Chmod(dst, info.Mode().Perm()),
		os.Chtimes(dst, info.ModTime(), info.ModTime())); err != nil {
		return fmt.Errorf("workspace: copy %s: %w", src, err)
	}

	return nil
}

// Dir returns the root of the copy.
func (t *Tree) Dir() string { return t.dir }

// Wrote reports whether the file at path, relative to the root, is no longer as
// the copy was made: written, made or removed there since.
func (t *Tree) Wrote(path string) bool {
	info, err := os.Lstat(filepath.Join(t.dir, path))
	if !t.known[path] {
		return err == nil
	}

	i := slices.IndexFunc(t.entries, func(e entry) bool { return e.path == path })

	return err != nil || stampOf(info) != t.entries[i].stamp
}

// record takes the stamp of the entry i of the copy as it is now.
func (t *Tree) record(i int) error {
	info, err := os.Lstat(filepath.Join(t.dir, t.entries[i].path))
	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}

	t.entries[i].stamp = stampOf(info)

	return nil
}

// Reset puts the copy back as it was made and reports whether anything had to
// be put back. It looks at every directory, so that a file made, removed or
// renamed anywhere is found, and at the files below scope, a path relative to
// the root: a file elsewhere that was only written to in place is not. A copy
// that cannot be put back returns an error and is of no more use.
func (t *Tree) Reset(scope string) (bool, error) {
	var (
		restore = make([]int, 0, 1)
		dirs    []int // directories that may hold something new
	)

	for i := range t.entries {
		e := &t.entries[i]

		if !e.stamp.mode.IsDir() && !within(scope, e.path) {
			continue
		}

		info, err := os.Lstat(filepath.Join(t.dir, e.path))
		if err == nil && stampOf(info) == e.stamp {
			continue
		}

		if e.stamp.mode.IsDir() {
			dirs = append(dirs, i)

			// A directory changes whenever what it holds does; only its own
			// permissions, or its being gone, are put back.
			if err == nil && info.Mode() == e.stamp.mode {
				continue
			}
		}

		restore = append(restore, i)
	}

	if len(restore) == 0 && len(dirs) == 0 {
		return false, nil
	}

	// A directory comes before what it holds, so it is readable and there by
	// the time that is put back.
	for _, i := range restore {
		if err := t.restore(t.entries[i]); err != nil {
			return true, err
		}
	}

	removed, err := t.removeNew(dirs)
	if err != nil {
		return true, err
	}

	// A file in a directory that was gone is not below scope, and is gone too.
	for _, i := range dirs {
		if err := t.restoreMissing(i); err != nil {
			return true, err
		}
	}

	for _, i := range append(restore, dirs...) {
		if err := t.record(i); err != nil {
			return true, err
		}
	}

	// A file that was made and removed again changes only the time of its
	// directory.
	return removed || len(restore) > 0, nil
}

// within reports whether path is scope or below it.
func within(scope, path string) bool {
	return scope == "." || scope == "" || path == scope || strings.HasPrefix(path, scope+string(filepath.Separator))
}

// removeNew removes what the directories dirs hold that the copy was not made
// with, and reports whether there was anything.
func (t *Tree) removeNew(dirs []int) (bool, error) {
	removed := false

	for _, i := range dirs {
		dir := filepath.Join(t.dir, t.entries[i].path)

		names, err := os.ReadDir(dir)
		if err != nil {
			return removed, fmt.Errorf("workspace: %w", err)
		}

		for _, name := range names {
			if t.known[filepath.Join(t.entries[i].path, name.Name())] {
				continue
			}

			removed = true

			if err := removeAll(filepath.Join(dir, name.Name())); err != nil {
				return removed, err
			}
		}
	}

	return removed, nil
}

// restoreMissing puts back what the directory dir was made with and no longer
// holds.
func (t *Tree) restoreMissing(dir int) error {
	at := t.entries[dir].path

	for i := range t.entries {
		if path := t.entries[i].path; path == "." || filepath.Dir(path) != at {
			continue
		}

		if _, err := os.Lstat(filepath.Join(t.dir, t.entries[i].path)); err == nil {
			continue
		}

		if err := t.restore(t.entries[i]); err != nil {
			return err
		}

		if err := t.record(i); err != nil {
			return err
		}

		if t.entries[i].stamp.mode.IsDir() {
			if err := t.restoreMissing(i); err != nil {
				return err
			}
		}
	}

	return nil
}

// restore puts the entry e of the copy back.
func (t *Tree) restore(e entry) error {
	dst, src := filepath.Join(t.dir, e.path), filepath.Join(t.src, e.path)

	if e.stamp.mode.IsDir() {
		if info, err := os.Lstat(dst); err == nil && info.IsDir() {
			if err := os.Chmod(dst, e.stamp.mode.Perm()); err != nil {
				return fmt.Errorf("workspace: %w", err)
			}

			return nil
		}
	}

	if err := removeAll(dst); err != nil {
		return err
	}

	var err error

	switch {
	case e.stamp.mode.IsDir():
		err = os.Mkdir(dst, e.stamp.mode.Perm())
	case e.stamp.mode&fs.ModeSymlink != 0:
		err = os.Symlink(e.link, dst)
	default:
		var info fs.FileInfo
		if info, err = os.Lstat(src); err == nil {
			err = copyFile(src, dst, info)
		}
	}

	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}

	return nil
}

// removeAll is os.RemoveAll that also removes what is in directories a test
// left without write permission.
func removeAll(path string) error {
	if err := os.RemoveAll(path); err == nil {
		return nil
	}

	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700) //nolint:gosec // A directory of the copy, about to be removed.
		}

		return nil
	})
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("workspace: %w", err)
	}

	return nil
}

// Remove deletes the copy.
func (t *Tree) Remove() error { return removeAll(t.dir) }
