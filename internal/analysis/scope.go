package analysis

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Scope is the set of production files that the package patterns of a command
// name, within one module.
type Scope struct {
	// root is the module that holds every target, or the common directory of
	// the targets when there is no module.
	root   string
	module bool

	trees []string // directories with every package below them
	dirs  []string // directories of single packages
	files []string
}

// TreeScope returns the scope of every package at or below dir.
func TreeScope(dir string) *Scope {
	s := &Scope{trees: []string{dir}, root: dir}
	if root := FindModuleRoot(dir); root != "" {
		s.root, s.module = root, true
	}

	return s
}

// ResolveScope returns the files that patterns name, relative to the working
// directory. A pattern is read as the go command reads it: a directory or an
// import path names that one package, one ending in "/..." the packages below
// it as well, and a .go file names itself. An existing directory written
// without "./" is that directory. Without patterns the scope is the whole
// module that holds the working directory.
//
// buildFlags and env are those of the go command, which resolves the patterns
// that are not paths; a nil env is this process's.
func ResolveScope(patterns, buildFlags, env []string) (*Scope, error) {
	if len(patterns) == 0 {
		wd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("failed to get the working directory: %w", err)
		}

		if root := FindModuleRoot(wd); root != "" {
			wd = root
		}

		return TreeScope(wd), nil
	}

	s := &Scope{}

	for _, pattern := range patterns {
		if err := s.add(pattern, buildFlags, env); err != nil {
			return nil, err
		}
	}

	if err := s.setRoot(); err != nil {
		return nil, err
	}

	return s, nil
}

// add adds what one pattern names.
func (s *Scope) add(pattern string, buildFlags, env []string) error {
	slashed := filepath.ToSlash(pattern)

	base, tree := strings.CutSuffix(slashed, "/...")
	if slashed == "..." {
		base, tree = ".", true
	} else if tree && base == "" {
		base = "/"
	}

	abs, err := filepath.Abs(filepath.FromSlash(base))
	if err != nil {
		return fmt.Errorf("failed to get absolute path: %w", err)
	}

	info, statErr := os.Stat(abs)

	switch {
	case strings.Contains(base, "..."):
		return s.addListed(pattern, buildFlags, env)
	case statErr == nil && info.IsDir() && tree:
		s.trees = append(s.trees, abs)
	case statErr == nil && info.IsDir():
		s.dirs = append(s.dirs, abs)
	case statErr == nil:
		return s.addFile(pattern, abs)
	case !errors.Is(statErr, fs.ErrNotExist):
		return fmt.Errorf("cannot read %s: %w", pattern, statErr)
	case isPathPattern(base) || strings.HasSuffix(base, ".go"):
		return fmt.Errorf("%s does not exist", pattern)
	default:
		return s.addListed(pattern, buildFlags, env)
	}

	return nil
}

// addFile adds a file named by itself.
func (s *Scope) addFile(pattern, abs string) error {
	switch {
	case !strings.HasSuffix(abs, ".go"):
		return fmt.Errorf("%s is not a Go file", pattern)
	case IsGoTestFile(abs):
		return fmt.Errorf("%s is a test file, which is not mutated: name the package or the file it tests", pattern)
	}

	s.files = append(s.files, abs)

	return nil
}

// isPathPattern reports whether a pattern can only be read as a path, never as
// an import path.
func isPathPattern(pattern string) bool {
	return filepath.IsAbs(filepath.FromSlash(pattern)) ||
		pattern == "." || pattern == ".." ||
		strings.HasPrefix(pattern, "./") || strings.HasPrefix(pattern, "../")
}

// addListed adds the packages the go command resolves pattern to, which must
// belong to the module of the working directory.
func (s *Scope) addListed(pattern string, buildFlags, env []string) error {
	wd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get the working directory: %w", err)
	}

	args := append([]string{"list", "-e", "-find", "-f", "{{.Dir}}\t{{if .Error}}{{printf \"%q\" .Error.Err}}{{end}}"}, buildFlags...)
	cmd := exec.Command("go", append(args, "--", pattern)...)
	cmd.Env = env

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("cannot resolve %s: %w: %s", pattern, err, strings.TrimSpace(stderr.String()))
	}

	root := FindModuleRoot(wd)
	found := false

	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		dir, problem, _ := strings.Cut(line, "\t")

		switch {
		case dir == "" && problem != "":
			return fmt.Errorf("no package matches %q (a directory is written ./%s): %s", pattern, pattern, problem)
		case dir == "":
			continue
		case root == "" || !isWithin(root, dir):
			return fmt.Errorf("%s is not part of the module in %s", pattern, wd)
		}

		s.dirs = append(s.dirs, dir)
		found = true
	}

	if !found {
		return fmt.Errorf("no packages match %q", pattern)
	}

	return nil
}

// OnlyPackages reports whether the scope names single packages and nothing
// else, so that no directory below them is included.
func (s *Scope) OnlyPackages() bool {
	return len(s.dirs) > 0 && len(s.trees) == 0 && len(s.files) == 0
}

// targets returns the directories and files the scope was given.
func (s *Scope) targets() []string {
	return slices.Concat(s.trees, s.dirs, s.files)
}

// setRoot finds the module of the targets, which must all be in the same one.
func (s *Scope) setRoot() error {
	for i, target := range s.targets() {
		dir := target
		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			dir = filepath.Dir(target)
		}

		root := FindModuleRoot(dir)
		if i == 0 {
			s.root, s.module = root, root != ""

			continue
		}

		if root != s.root {
			return fmt.Errorf("the patterns name packages of more than one module (%s is in another one): run gomu once per module", target)
		}
	}

	if !s.module {
		s.root = s.Dir()
	}

	return nil
}

// Root returns the module that holds the scope, or its common directory when
// there is no module.
func (s *Scope) Root() string {
	return s.root
}

// Dir returns the innermost directory that holds every target.
func (s *Scope) Dir() string {
	dirs := slices.Concat(s.trees, s.dirs)
	for _, f := range s.files {
		dirs = append(dirs, filepath.Dir(f))
	}

	if len(dirs) == 0 {
		return s.root
	}

	common := dirs[0]
	for _, dir := range dirs[1:] {
		for !isWithin(common, dir) && filepath.Dir(common) != common {
			common = filepath.Dir(common)
		}
	}

	return common
}

// Path returns the target when there is only one, and Dir otherwise.
func (s *Scope) Path() string {
	if targets := s.targets(); len(targets) == 1 {
		return targets[0]
	}

	return s.Dir()
}

// Contains reports whether the file at the absolute path file belongs to the
// scope. It says nothing about whether the file exists or is a Go source file.
func (s *Scope) Contains(file string) bool {
	dir := filepath.Dir(file)

	if slices.Contains(s.files, file) || slices.Contains(s.dirs, dir) {
		return true
	}

	return slices.ContainsFunc(s.trees, func(tree string) bool { return s.reaches(tree, dir) })
}

// reaches reports whether the pattern tree/... includes the package in dir. As
// for the go command, "..." leaves out testdata, vendor, directories starting
// with "_" or ".", and other modules; only what lies below tree counts, so a
// pattern that names one of them includes it.
func (s *Scope) reaches(tree, dir string) bool {
	if !isWithin(tree, dir) {
		return false
	}

	rel := GetRelativePath(tree, dir)
	if rel == "." {
		return true
	}

	below := tree

	for _, segment := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.HasPrefix(segment, ".") || strings.HasPrefix(segment, "_") || IsExcludedPath(segment) {
			return false
		}

		below = filepath.Join(below, segment)

		if _, err := os.Stat(filepath.Join(below, "go.mod")); err == nil && s.module {
			return false
		}
	}

	return true
}

// isWithin reports whether path is dir or lies below it.
func isWithin(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
