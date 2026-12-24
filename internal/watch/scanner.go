// Package watch waits for the files a module is built and tested from to change,
// and runs one pass for each change.
package watch

import (
	"crypto/sha256"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// State maps each watched file, named relative to the root with slashes, to a
// digest of its content.
type State map[string]string

// Diff returns the files that s and other do not agree on, in order.
func (s State) Diff(other State) []string {
	var names []string

	for name, sum := range s {
		if got, ok := other[name]; !ok || got != sum {
			names = append(names, name)
		}
	}

	for name := range other {
		if _, ok := s[name]; !ok {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return names
}

// stamped is the digest of a file as it was when its size and modification
// time were those.
type stamped struct {
	size, modified int64
	sum            string
}

// Scanner reads the State of a module directory. A file is read only when its
// size or modification time changed, so a scan of an unchanged tree costs no
// more than listing it. A file that is written with the content it had is not
// changed. It is not safe for concurrent use.
//
// Watched are the Go files, go.mod, go.sum, go.work and go.work.sum, the files
// of testdata directories, and the files added with Add. As the go command
// does, it passes over names that start with "." or "_"; vendor and
// node_modules are left out too.
type Scanner struct {
	root  string
	added map[string]bool
	seen  map[string]stamped
}

// NewScanner returns a Scanner of the directory root.
func NewScanner(root string) *Scanner {
	return &Scanner{root: root, added: make(map[string]bool), seen: make(map[string]stamped)}
}

// Scan returns the watched files as they are now. What cannot be read is left
// out.
func (s *Scanner) Scan() State {
	state := make(State, len(s.seen))

	// The error of the walk is that of the callback, which never returns one.
	_ = filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == s.root {
			return nil //nolint:nilerr // A directory may vanish while it is walked.
		}

		name := s.relative(path)
		inTestdata := slices.Contains(strings.Split(name, "/"), "testdata")

		switch {
		case d.IsDir() && skippedDir(d.Name(), inTestdata):
			return filepath.SkipDir
		case !d.IsDir() && watched(d.Name(), inTestdata):
			s.read(state, name)
		}

		return nil
	})

	for name := range s.added {
		s.read(state, name)
	}

	maps.DeleteFunc(s.seen, func(name string, _ stamped) bool {
		_, ok := state[name]

		return !ok
	})

	return state
}

// Add watches the files at paths as well and returns those of them that were
// not watched before, as they are now.
func (s *Scanner) Add(paths []string) State {
	added := State{}

	for _, path := range paths {
		name := s.relative(path)
		if _, ok := s.seen[name]; ok || s.added[name] {
			continue
		}

		s.added[name] = true
		s.read(added, name)
	}

	return added
}

func (s *Scanner) relative(path string) string {
	rel, err := filepath.Rel(s.root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}

	return filepath.ToSlash(rel)
}

// read puts the digest of the file name into state, unless there is no such
// file.
func (s *Scanner) read(state State, name string) {
	path := filepath.Join(s.root, filepath.FromSlash(name))

	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return
	}

	last, ok := s.seen[name]
	if !ok || last.size != info.Size() || last.modified != info.ModTime().UnixNano() {
		content, err := os.ReadFile(path)
		if err != nil {
			return
		}

		sum := sha256.Sum256(content)
		last = stamped{size: info.Size(), modified: info.ModTime().UnixNano(), sum: string(sum[:])}
		s.seen[name] = last
	}

	state[name] = last.sum
}

func skippedDir(name string, inTestdata bool) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}

	return !inTestdata && (strings.HasPrefix(name, "_") || name == "vendor" || name == "node_modules")
}

func watched(name string, inTestdata bool) bool {
	switch {
	case strings.HasPrefix(name, "."):
		return false
	case inTestdata:
		return true
	case strings.HasPrefix(name, "_"):
		return false
	}

	return strings.HasSuffix(name, ".go") || isModuleFile(name)
}

func isModuleFile(name string) bool {
	switch name {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return true
	}

	return false
}
