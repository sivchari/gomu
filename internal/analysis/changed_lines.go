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
	"strconv"
	"strings"

	"github.com/sivchari/gomu/internal/ignore"
)

// LineRange is an inclusive range of physical source lines.
type LineRange struct {
	Start int
	End   int
}

const defaultBaseBranch = "main"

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

// GetChangedLines compares the merge base (or an explicit base commit) with
// HEAD or the working tree. Renames are treated as deletion plus addition.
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

	var baseOutput []byte

	if baseSHA == "" {
		if baseBranch == "" {
			baseBranch = defaultBaseBranch
		}

		baseOutput, err = changedLinesGit(root, "merge-base", "--", "HEAD", baseBranch)
		if err != nil {
			return nil, fmt.Errorf("find merge base of HEAD and %q; ensure the base ref is available: %w", baseBranch, err)
		}
	} else {
		baseOutput, err = changedLinesGit(root, "rev-parse", "--verify", "--end-of-options", baseSHA+"^{commit}")
		if err != nil {
			return nil, fmt.Errorf("resolve base commit %q: %w", baseSHA, err)
		}
	}

	base := strings.TrimSpace(string(baseOutput))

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
