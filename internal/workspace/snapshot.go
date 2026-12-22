package workspace

import (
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

// Take records the files below root, leaving out the directory skip.
func Take(root, skip string) (Snapshot, error) {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}

	s := Snapshot{root: root, skip: skip, files: map[string]stamp{}}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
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

		info, err := d.Info()
		if err != nil {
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
	now, err := Take(s.root, s.skip)
	if err != nil {
		return "", err
	}

	paths := slices.Collect(maps.Keys(s.files))
	for path := range now.files {
		if _, known := s.files[path]; !known {
			paths = append(paths, path)
		}
	}

	slices.Sort(paths)

	for _, path := range paths {
		before, was := s.files[path]
		after, is := now.files[path]

		if was != is || before != after {
			rel, err := filepath.Rel(s.root, path)
			if err != nil {
				return path, nil //nolint:nilerr // The whole path names the file as well.
			}

			return rel, nil
		}
	}

	return "", nil
}
