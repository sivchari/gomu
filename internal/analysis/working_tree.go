package analysis

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/sivchari/gomu/internal/tempdir"
)

// Use the index only for path discovery. A staged deletion may already have
// been restored on disk, and the index can contain different text at any line.
func (g *GitIntegration) workingTreeLines(root, base, target string, scope *Scope, spell func(string) string) (map[string][]LineRange, error) {
	paths, err := workingTreePaths(root, base, target)
	if err != nil {
		return nil, err
	}

	selection := make(map[string][]LineRange)
	dirs := map[string]bool{".": true}

	for file, blob := range paths {
		file = filepath.FromSlash(file)
		path := filepath.Join(root, file)

		absPath := spell(path)
		if !scope.Contains(absPath) || !g.includesSourcePath(scope, absPath) {
			continue
		}

		inTree, err := workingTreeDir(root, filepath.Dir(file), dirs)
		if err != nil {
			return nil, err
		}

		if !inTree {
			continue
		}

		regular, err := workingSourceIsRegular(root, path)
		if err != nil {
			return nil, fmt.Errorf("stat %q: %w", file, err)
		}

		if !regular || (!g.includeGenerated && IsGeneratedFile(path)) {
			continue
		}

		ranges, err := workingFileRanges(root, blob, path)
		if err != nil {
			return nil, fmt.Errorf("compare working tree file %q: %w", file, err)
		}

		if len(ranges) != 0 {
			selection[absPath] = ranges
		}
	}

	return selection, nil
}

// A Go filename can be a symlink. Compare the contents compiled through it
// when the target is a regular file inside this working tree.
func workingSourceIsRegular(root, path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("stat source: %w", err)
	}

	if info.Mode()&os.ModeSymlink == 0 {
		return info.Mode().IsRegular(), nil
	}

	target, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("resolve source link: %w", err)
	}

	if !filepath.IsLocal(GetRelativePath(root, target)) {
		return false, nil
	}

	info, err = os.Stat(target)
	if err != nil {
		return false, fmt.Errorf("stat source: %w", err)
	}

	return info.Mode().IsRegular(), nil
}

// Git can still list cached children of a directory replaced on disk by a
// symlink or a regular file. Check each ancestor once, without following links.
func workingTreeDir(root, dir string, dirs map[string]bool) (bool, error) {
	if ok, known := dirs[dir]; known {
		return ok, nil
	}

	ok, err := workingTreeDir(root, filepath.Dir(dir), dirs)
	if err != nil {
		return false, err
	}

	if ok {
		info, err := os.Lstat(filepath.Join(root, dir))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("stat directory %q: %w", dir, err)
		}

		ok = err == nil && info.IsDir()
	}

	dirs[dir] = ok

	return ok, nil
}

func workingTreePaths(root, base, target string) (map[string]string, error) {
	current, err := changedLinesGit(root, "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", target)
	if err != nil {
		return nil, err
	}

	paths := make(map[string]string)

	for name := range strings.SplitSeq(string(current), "\x00") {
		if IsGoSourceFile(name) && !IsExcludedPath(name) {
			paths[name] = ""
		}
	}

	tree, err := changedLinesGit(root, "ls-tree", "-r", "-z", base, "--", target)
	if err != nil {
		return nil, err
	}

	for entry := range strings.SplitSeq(string(tree), "\x00") {
		if entry == "" {
			continue
		}

		header, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(header)

		if !ok || len(fields) != 3 {
			return nil, fmt.Errorf("invalid ls-tree entry %q", entry)
		}

		// Base-only paths have no eligible destination: they have disappeared
		// or Git now ignores them. A restored, nonignored file is in ls-files.
		if _, current := paths[name]; !current || fields[1] != "blob" {
			continue
		}

		blob := fields[2]
		if fields[0] == "120000" {
			// The symlink blob contains a filename. Ask Git for the file it
			// referred to in the base tree, including through chained links.
			out, err := changedLinesGitInput(root, strings.NewReader(base+":"+name+"\x00"),
				"cat-file", "--batch-check=%(objecttype) %(objectname)", "--follow-symlinks", "-z")
			if err != nil {
				return nil, err
			}

			blob = "" // There is no baseline source for a dangling or external link.
			if id, ok := strings.CutPrefix(strings.TrimSuffix(string(out), "\n"), "blob "); ok {
				blob = id
			}
		}

		paths[name] = blob
	}

	return paths, nil
}

func workingFileRanges(root, blob, path string) ([]LineRange, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read source: %w", err)
	}

	if blob == "" {
		n := bytes.Count(src, []byte{'\n'})
		if len(src) != 0 && src[len(src)-1] != '\n' {
			n++
		}

		if n == 0 {
			return nil, nil
		}

		return []LineRange{{Start: 1, End: n}}, nil
	}

	// A normal checkout may use CRLF even though Git stores LF. Both delimit
	// the same physical lines. Do not run arbitrary Git clean filters, which
	// can add or remove lines before comparison.
	if matchesBlob(blob, src) || (bytes.Contains(src, []byte("\r\n")) &&
		matchesBlob(blob, bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n")))) {
		return nil, nil
	}

	before, err := changedLinesGit(root, "cat-file", "blob", blob)
	if err != nil {
		return nil, err
	}

	return diffWorkingSource(before, src)
}

// Compare the raw disk bytes using the repository's object ID format. This
// avoids fetching the blob or spawning a diff process for unchanged sources.
func matchesBlob(id string, src []byte) bool {
	h := sha1.New()
	if len(id) == sha256.Size*2 {
		h = sha256.New()
	}

	fmt.Fprintf(h, "blob %d\x00", len(src))
	h.Write(src)

	return fmt.Sprintf("%x", h.Sum(nil)) == id
}

func diffWorkingSource(before, after []byte) ([]LineRange, error) {
	// Neutral paths keep repository clean filters and attributes from changing
	// the physical lines that the Go parser sees.
	held, err := tempdir.New("", "gomu-diff-*")
	if err != nil {
		return nil, fmt.Errorf("create diff directory: %w", err)
	}

	defer func() { _ = held.Remove() }()

	dir := held.Path

	if err := os.WriteFile(filepath.Join(dir, "source"), after, 0600); err != nil {
		return nil, fmt.Errorf("write diff input: %w", err)
	}

	cmd := exec.CommandContext(context.Background(), "git", "--git-dir=.", "--work-tree=.",
		"-c", "core.attributesFile="+os.DevNull, "-c", "core.autocrlf=false", "diff",
		"--no-index", "--unified=0", "--inter-hunk-context=0", "--no-renames", "--no-ext-diff",
		"--no-textconv", "--no-color", "--text", "--ignore-cr-at-eol", "--", "-", "source")
	cmd.Dir = dir
	// GIT_DIFF_OPTS overrides even an explicit --unified=0. System-wide
	// attributes, like user and repository attributes, can run clean filters.
	cmd.Env = append(cmd.Environ(), "GIT_DIFF_OPTS=", "GIT_ATTR_NOSYSTEM=1")
	cmd.Stdin = bytes.NewReader(before)

	patch, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, fmt.Errorf("git diff --no-index: %w", err)
		}
	}

	return parseChangedLineRanges(patch)
}
