package analysis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sivchari/gomu/internal/ignore"
)

// LineRange is an inclusive range of physical source lines.
type LineRange struct {
	Start int
	End   int
}

var changedLineHunk = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// ChangedLinesTarget returns the canonical target and its package directory.
// In working-tree mode a linked source belongs to the package containing the
// link; its destination can have another name or reside in another package.
func (g *GitIntegration) ChangedLinesTarget(workingTree bool) (target, dir string, err error) {
	target, err = filepath.Abs(g.workDir)
	if err != nil {
		return "", "", fmt.Errorf("resolve changed-lines target: %w", err)
	}

	info, err := os.Stat(target)
	if err != nil {
		return "", "", fmt.Errorf("stat changed-lines target: %w", err)
	}

	if workingTree && !info.IsDir() {
		dir, err = filepath.EvalSymlinks(filepath.Dir(target))
		if err != nil {
			return "", "", fmt.Errorf("resolve changed-lines directory: %w", err)
		}

		return filepath.Join(dir, filepath.Base(target)), dir, nil
	}

	target, err = filepath.EvalSymlinks(target)
	if err != nil {
		return "", "", fmt.Errorf("resolve changed-lines target: %w", err)
	}

	dir = target
	if !info.IsDir() {
		dir = filepath.Dir(target)
	}

	return target, dir, nil
}

// GetChangedLines returns the lines added or modified since baseSHA, or, when
// it is empty, since HEAD left baseBranch (see MergeBase). With workingTree the
// files on disk are compared, uncommitted and untracked ones included, and
// otherwise HEAD, which the files have to match. Renames are treated as
// deletion plus addition.
func (g *GitIntegration) GetChangedLines(baseBranch, baseSHA string, workingTree bool) (map[string][]LineRange, error) {
	target, dir, err := g.ChangedLinesTarget(workingTree)
	if err != nil {
		return nil, err
	}

	gitDir := g.workDir
	if target != dir {
		gitDir = filepath.Dir(gitDir)
	}

	rootOutput, err := changedLinesGit(gitDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("changed-lines requires a Git repository and git on PATH: %w", err)
	}

	root := strings.TrimSuffix(string(rootOutput), "\n")

	relTarget, err := filepath.Rel(root, target)
	if err != nil {
		return nil, fmt.Errorf("resolve changed-lines target relative to Git root: %w", err)
	}

	name, base, err := linesBase(gitDir, baseBranch, baseSHA)
	if err != nil {
		return nil, err
	}

	g.compared = comparison{name: name, commit: base, workingTree: workingTree}

	info, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("stat changed-lines target: %w", err)
	}

	scope, err := g.changedLinesScope(info.IsDir())
	if err != nil {
		return nil, err
	}

	relTarget = filepath.ToSlash(relTarget)
	// Paths are spelled as the scope spells them, which Git's physical ones
	// may not be.
	absDir, err := filepath.Abs(gitDir)
	if err != nil {
		return nil, fmt.Errorf("resolve changed-lines directory: %w", err)
	}

	spell := func(path string) string { return filepath.Join(absDir, GetRelativePath(dir, path)) }

	if workingTree {
		return g.workingTreeLines(root, base, relTarget, scope, spell)
	}

	return g.committedLines(root, base, relTarget, scope, spell)
}

func (g *GitIntegration) committedLines(root, base, relTarget string, scope *Scope, spell func(string) string) (map[string][]LineRange, error) {
	patch, err := changedLinesGit(root, "diff",
		"--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--text",
		"--no-relative", "--src-prefix=a/", "--dst-prefix=b/",
		"--unified=0", "--inter-hunk-context=0", "--diff-filter=AMT",
		base, "HEAD", "--", relTarget)
	if err != nil {
		return nil, fmt.Errorf("read changed lines: %w", err)
	}

	changed, err := parseChangedFiles(patch)
	if err != nil {
		return nil, err
	}

	status, err := changedLinesGit(root, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=no", "--", relTarget)
	if err != nil {
		return nil, fmt.Errorf("check changed source files: %w", err)
	}

	dirty := make(map[string]bool)

	for _, entry := range bytes.Split(status, []byte{0}) {
		if len(entry) >= 3 {
			dirty[string(entry[3:])] = true
		}
	}

	selection := make(map[string][]LineRange)

	for file, ranges := range changed {
		if !IsGoSourceFile(file) || IsExcludedPath(file) || len(ranges) == 0 {
			continue
		}

		absPath := spell(filepath.Join(root, filepath.FromSlash(file)))
		if !scope.Contains(absPath) || g.ignored(scope, absPath) {
			continue
		}

		if dirty[file] {
			return nil, fmt.Errorf("changed-lines source file %q has staged or unstaged changes; commit or restore it so its lines match HEAD", file)
		}

		if g.isMutationTarget(scope, absPath) {
			selection[absPath] = ranges
		}
	}

	return selection, nil
}

// comparison is what the last GetChangedLines compared with.
type comparison struct {
	name, commit string
	workingTree  bool
}

// linesBase returns the commit changed lines are counted from and the name the
// user knows it by.
func linesBase(dir, branch, sha string) (name, commit string, err error) {
	if sha != "" {
		out, err := changedLinesGit(dir, "rev-parse", "--verify", "--end-of-options", sha+"^{commit}")
		if err != nil {
			return "", "", fmt.Errorf("resolve base commit %q: %w", sha, err)
		}

		return sha, strings.TrimSpace(string(out)), nil
	}

	name, commit, err = NewGitIntegration(dir).MergeBase(branch)
	if err != nil {
		var cannot *baseError
		if errors.As(err, &cannot) {
			// Its advice to mutate everything does not apply here.
			return "", "", fmt.Errorf("find the merge base to compare with: %s; name a branch with --base-branch or a commit with --base-sha", cannot.reason)
		}

		return "", "", fmt.Errorf("find the merge base to compare with: %w", err)
	}

	return name, commit, nil
}

// ComparedBase returns the name of what the last GetChangedLines compared with.
func (g *GitIntegration) ComparedBase() string {
	return g.compared.name
}

// TestsChanged reports whether a test file of a package in the scope changed in
// what the last GetChangedLines compared.
func (g *GitIntegration) TestsChanged() (bool, error) {
	names, err := g.changedNames(g.compared.commit, g.compared.workingTree)
	if err != nil {
		return false, fmt.Errorf("list changed test files: %w", err)
	}

	dir, err := filepath.Abs(g.workDir)
	if err != nil {
		return false, fmt.Errorf("resolve changed-lines directory: %w", err)
	}

	scope := g.targets()

	return slices.ContainsFunc(names, func(name string) bool {
		path := filepath.Join(dir, name)

		return IsGoTestFile(path) && (scope.Contains(path) || slices.ContainsFunc(scope.files, func(file string) bool {
			return filepath.Dir(file) == filepath.Dir(path)
		}))
	}), nil
}

// changedLinesScope returns the scope that limits the selection. Without one
// that was set, it is the work directory or file, and ignore patterns are
// relative to the directory of the ignore file.
func (g *GitIntegration) changedLinesScope(isDir bool) (*Scope, error) {
	if g.scope != nil {
		return g.scope, nil
	}

	workDir, err := filepath.Abs(g.workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve changed-lines target: %w", err)
	}

	scope := TreeScope(workDir)
	if !isDir {
		scope = &Scope{files: []string{workDir}, root: filepath.Dir(workDir)}
	}

	if g.ignoreParser != nil {
		ignoreFile, err := ignore.FindIgnoreFile(workDir)
		if err != nil {
			return nil, fmt.Errorf("find the ignore file: %w", err)
		}

		if ignoreFile != "" {
			scope.root = filepath.Dir(ignoreFile)
		}
	}

	return scope, nil
}

func changedLinesGit(dir string, args ...string) ([]byte, error) {
	return changedLinesGitInput(dir, nil, args...)
}

func changedLinesGitInput(dir string, input io.Reader, args ...string) ([]byte, error) {
	gitCommand := args[0]
	args = append([]string{"--literal-pathspecs", "--no-optional-locks"}, args...)
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Stdin = input

	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil, fmt.Errorf("git %s: %w: %s", gitCommand, err, strings.TrimSpace(string(exitErr.Stderr)))
		}

		return nil, fmt.Errorf("git %s: %w", gitCommand, err)
	}

	return output, nil
}

func parseChangedLineRanges(patch []byte) ([]LineRange, error) {
	var ranges []LineRange

	for _, line := range bytes.Split(patch, []byte{'\n'}) {
		if !bytes.HasPrefix(line, []byte("@@ ")) {
			continue
		}

		match := changedLineHunk.FindSubmatch(line)
		if match == nil {
			return nil, fmt.Errorf("invalid diff hunk header %q", line)
		}

		start, err := strconv.Atoi(string(match[1]))
		if err != nil {
			return nil, fmt.Errorf("invalid diff line number: %w", err)
		}

		count := 1
		if len(match[2]) != 0 {
			count, err = strconv.Atoi(string(match[2]))
			if err != nil {
				return nil, fmt.Errorf("invalid diff line count: %w", err)
			}
		}

		if count > 0 {
			ranges = append(ranges, LineRange{Start: start, End: start + count - 1})
		}
	}

	return ranges, nil
}

// parseChangedFiles reads destination paths only from patch headers.
// Content resembling a header inside a hunk is handled by the range parser.
func parseChangedFiles(patch []byte) (map[string][]LineRange, error) {
	files := make(map[string][]LineRange)

	for _, section := range bytes.Split(patch, []byte("\ndiff --git ")) {
		header, _, _ := bytes.Cut(section, []byte("\n@@ "))
		for _, line := range bytes.Split(header, []byte{'\n'}) {
			if !bytes.HasPrefix(line, []byte("+++ ")) {
				continue
			}

			path := strings.TrimSuffix(string(line[4:]), "\t")
			if strings.HasPrefix(path, "\"") {
				decoded, err := strconv.Unquote(path)
				if err != nil {
					return nil, fmt.Errorf("decode diff path: %w", err)
				}

				path = decoded
			}

			if path == "/dev/null" {
				continue
			}

			if !strings.HasPrefix(path, "b/") {
				return nil, fmt.Errorf("invalid diff destination %q", path)
			}

			ranges, err := parseChangedLineRanges(section)
			if err != nil {
				return nil, err
			}

			path = strings.TrimPrefix(path, "b/")
			files[path] = append(files[path], ranges...)
		}
	}

	return files, nil
}
