package analysis

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// GitIntegration provides Git integration functionality.
type GitIntegration struct {
	workDir          string
	ignoreParser     IgnoreParser
	includeGenerated bool
	buildContext     *BuildContext
	scope            *Scope
	compared         comparison
}

// NewGitIntegration creates a new Git integration.
func NewGitIntegration(workDir string) *GitIntegration {
	return &GitIntegration{
		workDir: workDir,
	}
}

// SetIgnoreParser sets the ignore parser for the Git integration.
func (g *GitIntegration) SetIgnoreParser(parser IgnoreParser) {
	g.ignoreParser = parser
}

// SetIncludeGenerated controls whether files carrying the standard Go
// generated-code marker are eligible as mutation targets. It is false by
// default.
func (g *GitIntegration) SetIncludeGenerated(include bool) {
	g.includeGenerated = include
}

// SetBuildContext restricts discovered files to those the active Go build
// configuration includes. A nil context imposes no restriction.
func (g *GitIntegration) SetBuildContext(bc *BuildContext) {
	g.buildContext = bc
}

// SetScope restricts discovered files to those of s. Without one, every
// package at or below the work directory is in scope.
func (g *GitIntegration) SetScope(s *Scope) {
	g.scope = s
}

// targets returns the scope of the discovery.
func (g *GitIntegration) targets() *Scope {
	if g.scope != nil {
		return g.scope
	}

	return TreeScope(g.workDir)
}

// IsGitRepository reports whether the work directory is inside a Git
// repository.
func (g *GitIntegration) IsGitRepository() bool {
	for dir := g.workDir; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}

		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

// Head returns the commit that is checked out, or "" where git cannot tell.
func (g *GitIntegration) Head() string {
	commit, err := g.output("rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return ""
	}

	return commit
}

// GetChangedFiles returns the files changed since HEAD left the base branch, or
// the default branch when baseBranch is empty, uncommitted and untracked ones
// included.
func (g *GitIntegration) GetChangedFiles(baseBranch string) ([]string, error) {
	if !g.IsGitRepository() {
		return nil, fmt.Errorf("not a git repository")
	}

	_, commit, err := g.MergeBase(baseBranch)
	if err != nil {
		return nil, fmt.Errorf("failed to get merge base: %w", err)
	}

	return g.changedGoFiles(commit, true)
}

// GetChangedFilesSince returns the Go files changed between baseSHA and HEAD.
//
// It compares the two trees directly, so it works on a shallow clone as long
// as baseSHA itself has been fetched.
func (g *GitIntegration) GetChangedFilesSince(baseSHA string) ([]string, error) {
	if !g.IsGitRepository() {
		return nil, fmt.Errorf("not a git repository")
	}

	if !g.hasCommit(baseSHA) {
		return nil, &baseError{
			fmt.Sprintf("base commit %q is not in this clone", baseSHA),
			"fetch it first: git fetch --depth=1 origin " + baseSHA,
		}
	}

	return g.changedGoFiles(baseSHA, false)
}

// changedGoFiles returns the eligible Go source files changed since rev, as
// absolute paths. With worktree it compares rev with the files as they are on
// disk, untracked ones included, and otherwise with HEAD.
func (g *GitIntegration) changedGoFiles(rev string, worktree bool) ([]string, error) {
	changed, err := g.changedNames(rev, worktree)
	if err != nil {
		return nil, fmt.Errorf("failed to get changed files: %w", err)
	}

	scope := g.targets()
	goFiles := []string{}
	add := func(absPath string) {
		if _, err := os.Stat(absPath); err == nil && scope.Contains(absPath) && g.isMutationTarget(scope, absPath) {
			goFiles = append(goFiles, absPath)
		}
	}

	for _, file := range changed {
		absPath := filepath.Join(g.workDir, file)

		switch {
		case IsGoTestFile(file):
			// What the tests of a package catch changed, so all of it counts.
			for _, source := range packageSources(filepath.Dir(absPath)) {
				add(source)
			}
		case IsGoSourceFile(file):
			add(absPath)
		}
	}

	slices.Sort(goFiles)

	return slices.Compact(goFiles), nil
}

// packageSources returns the Go source files of the package in dir, none if
// the directory is gone. Like the go command it passes over names that start
// with "_" or ".".
func packageSources(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var files []string

	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && IsGoSourceFile(name) && !strings.HasPrefix(name, "_") && !strings.HasPrefix(name, ".") {
			files = append(files, filepath.Join(dir, name))
		}
	}

	return files
}

// changedNames returns the names of the files that changed, relative to the
// work directory and only of what lies below it.
func (g *GitIntegration) changedNames(rev string, worktree bool) ([]string, error) {
	// --relative: git otherwise names files from the root of the repository.
	diff := []string{"diff", "--name-only", "--relative", "--no-renames", "-z", rev}
	if !worktree {
		diff = append(diff, "HEAD")
	}

	out, err := g.output(append(diff, "--")...)
	if err != nil {
		return nil, err
	}

	names := strings.Split(out, "\x00")

	if worktree {
		untracked, err := g.output("ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return nil, err
		}

		names = append(names, strings.Split(untracked, "\x00")...)
	}

	return names, nil
}

// isMutationTarget reports whether a Go source file passes .gomuignore, the
// generated-file exclusion and the active build configuration. Ignore patterns
// are relative to the root of the scope, so that they mean the same whichever
// packages a run names.
func (g *GitIntegration) isMutationTarget(scope *Scope, absPath string) bool {
	return g.includesSourcePath(scope, absPath) && (g.includeGenerated || !IsGeneratedFile(absPath))
}

// includesSourcePath applies filters that do not require opening the source.
func (g *GitIntegration) includesSourcePath(scope *Scope, absPath string) bool {
	return !g.ignored(scope, absPath) && g.buildContext.IsActive(absPath)
}

// ignored reports whether .gomuignore excludes the file.
func (g *GitIntegration) ignored(scope *Scope, absPath string) bool {
	return g.ignoreParser != nil && g.ignoreParser.ShouldIgnore(GetRelativePath(scope.Root(), absPath))
}

// GetCurrentBranch returns the current Git branch name.
func (g *GitIntegration) GetCurrentBranch() (string, error) {
	if !g.IsGitRepository() {
		return "", fmt.Errorf("not a git repository")
	}

	ctx := context.Background()
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = g.workDir

	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to get current branch: %w", err)
	}

	return strings.TrimSpace(string(output)), nil
}

// GetAllGoFiles returns every eligible Go source file of the scope.
func (g *GitIntegration) GetAllGoFiles() ([]string, error) {
	var goFiles []string

	scope := g.targets()
	seen := make(map[string]bool)

	for _, target := range scope.targets() {
		err := filepath.Walk(target, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}

			if info.IsDir() {
				if path != target && g.skipDirectory(scope, path) {
					return filepath.SkipDir
				}

				return nil
			}

			// Only include Go source files (not test files)
			if !seen[path] && IsGoSourceFile(path) && scope.Contains(path) && g.isMutationTarget(scope, path) {
				seen[path] = true
				goFiles = append(goFiles, path)
			}

			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("failed to walk directory: %w", err)
		}
	}

	return goFiles, nil
}

// skipDirectory reports whether nothing in dir can be a target: no pattern
// reaches it, or .gomuignore excludes it.
func (g *GitIntegration) skipDirectory(scope *Scope, dir string) bool {
	if g.ignoreParser != nil && g.ignoreParser.ShouldIgnore(GetRelativePath(scope.Root(), dir)) {
		return true
	}

	return !slices.ContainsFunc(scope.trees, func(tree string) bool { return scope.reaches(tree, dir) })
}

// HasUncommittedChanges checks if there are uncommitted changes.
func (g *GitIntegration) HasUncommittedChanges() (bool, error) {
	if !g.IsGitRepository() {
		return false, fmt.Errorf("not a git repository")
	}

	ctx := context.Background()
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain")
	cmd.Dir = g.workDir

	output, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("failed to check git status: %w", err)
	}

	return strings.TrimSpace(string(output)) != "", nil
}
