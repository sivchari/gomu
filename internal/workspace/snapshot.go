package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
)

// Snapshot is the files of a tree as they were at one moment, without the names
// Copy leaves out.
type Snapshot struct {
	root, skip string
	files      map[string]stamp
}

// Take records the files below root, leaving out the directory skip. A file
// that goes away while the tree is walked is not recorded.
func Take(root, skip string) (Snapshot, error) {
	return takeTree(root, skip, func(string) {})
}

// takeTree is Take, and calls listed with each file before it reads it.
func takeTree(root, skip string, listed func(path string)) (Snapshot, error) {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}

	s := Snapshot{root: root, skip: skip, files: map[string]stamp{}}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			if path != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}

			return fmt.Errorf("walk %s: %w", path, err)
		case path != root && (skipped[d.Name()] || path == skip):
			if d.IsDir() {
				return filepath.SkipDir
			}

			return nil
		case d.IsDir():
			return nil
		case len(s.files) >= maxEntries:
			return errTooLarge
		}

		listed(path)

		info, err := d.Info()
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return fmt.Errorf("walk %s: %w", path, err)
		}

		s.files[path] = stampOf(info)

		return nil
	})
	if err != nil {
		return Snapshot{}, fmt.Errorf("workspace: %w", err)
	}

	return s, nil
}

// Changed returns a file that was made, removed or written since the snapshot,
// relative to the root, or "" when there is none. A file made and removed again
// since is not one.
func (s Snapshot) Changed() (string, error) {
	changed, err := s.ChangedFiles()
	if err != nil || len(changed) == 0 {
		return "", err
	}

	return changed[0], nil
}

// ChangedFiles returns, in order, all the files that Changed looks for.
func (s Snapshot) ChangedFiles() ([]string, error) {
	now, err := Take(s.root, s.skip)
	if err != nil {
		return nil, err
	}

	paths := slices.Collect(maps.Keys(s.files))
	for path := range now.files {
		if _, known := s.files[path]; !known {
			paths = append(paths, path)
		}
	}

	slices.Sort(paths)

	var changed []string

	for _, path := range paths {
		before, was := s.files[path]
		after, is := now.files[path]

		if was != is || before != after {
			rel, err := filepath.Rel(s.root, path)
			if err != nil {
				rel = path // The whole path names the file as well.
			}

			changed = append(changed, rel)
		}
	}

	return changed, nil
}
