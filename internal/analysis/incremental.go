package analysis

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// Why a file is, or is not, part of a run.
const (
	inScopeReason     = "In scope"
	missingFileReason = "File does not exist"
)

// IncrementalAnalyzer decides which files a run covers: the files that changed
// against a base commit when incremental analysis is on, every Go file
// otherwise. It says nothing about whether a file's results are up to date;
// that is decided per mutant from the stored results.
type IncrementalAnalyzer struct {
	git              *GitIntegration
	workDir          string
	baseBranch       string
	baseSHA          string
	ignoreParser     IgnoreParser
	incremental      bool
	includeGenerated bool
	selection        Selection
}

// Selection says how the files of a run were chosen.
type Selection struct {
	// All is set when the run covers every file of its scope.
	All bool
	// Base is what the files were compared with; empty when nothing was.
	Base string
	// Note tells the user, in one line, what is mutated and why. It is empty
	// when incremental analysis is off.
	Note string
}

// IgnoreParser defines the interface for ignore file parsing.
type IgnoreParser interface {
	ShouldIgnore(filePath string) bool
}

// NewIncrementalAnalyzer creates a new incremental analyzer.
//
// When incremental is false every existing Go file is in scope. An empty
// baseBranch means the default branch of the repository, and then, when there
// is nothing to compare with or nothing has changed, every file is in scope. A
// base that was named, here or with SetBaseSHA, limits the run to the changes,
// even to none, and one that cannot be used is an error.
func NewIncrementalAnalyzer(workDir string, incremental bool, baseBranch string) (*IncrementalAnalyzer, error) {
	// Validate that the workDir exists
	if _, err := os.Stat(workDir); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("work directory does not exist: %s", workDir)
		}

		return nil, fmt.Errorf("error accessing work directory: %w", err)
	}

	return &IncrementalAnalyzer{
		git:         NewGitIntegration(workDir),
		workDir:     workDir,
		baseBranch:  baseBranch,
		incremental: incremental,
	}, nil
}

// SetBaseSHA sets the commit to diff against instead of the base branch.
//
// When set, changed files come from a tree diff against sha, so no git history
// is needed and shallow clones work.
func (a *IncrementalAnalyzer) SetBaseSHA(sha string) {
	a.baseSHA = sha
}

// SetScope restricts the run to the files of s, which lie at or below the work
// directory.
func (a *IncrementalAnalyzer) SetScope(s *Scope) {
	a.git.SetScope(s)
}

// SetIgnoreParser sets the ignore parser for the analyzer.
func (a *IncrementalAnalyzer) SetIgnoreParser(parser IgnoreParser) {
	a.ignoreParser = parser
	a.git.SetIgnoreParser(parser)
}

// SetIncludeGenerated controls whether files carrying the standard Go
// generated-code marker are eligible as mutation targets. It is false by
// default.
func (a *IncrementalAnalyzer) SetIncludeGenerated(include bool) {
	a.includeGenerated = include
	a.git.SetIncludeGenerated(include)
}

// SetBuildContext restricts mutation targets to files the active Go build
// configuration includes. A nil context imposes no restriction.
func (a *IncrementalAnalyzer) SetBuildContext(bc *BuildContext) {
	a.git.SetBuildContext(bc)
}

// FileAnalysisResult says whether a file is part of the run.
type FileAnalysisResult struct {
	FilePath    string
	NeedsUpdate bool
	Reason      string
}

// AnalyzeFiles determines which files the run covers.
func (a *IncrementalAnalyzer) AnalyzeFiles() ([]FileAnalysisResult, error) {
	files, err := a.getFilesToAnalyze()
	if err != nil {
		return nil, fmt.Errorf("failed to get files to analyze: %w", err)
	}

	results := make([]FileAnalysisResult, 0, len(files))

	for _, file := range files {
		results = append(results, a.analyzeFile(file))
	}

	return results, nil
}

// Selection says how the files of the last analysis were chosen.
func (a *IncrementalAnalyzer) Selection() Selection {
	return a.selection
}

// getFilesToAnalyze returns the list of files that should be analyzed.
func (a *IncrementalAnalyzer) getFilesToAnalyze() ([]string, error) {
	a.selection = Selection{All: true}

	if !a.incremental {
		return a.git.GetAllGoFiles()
	}

	files, base, err := a.changedFiles()
	if err != nil {
		var cannot *baseError
		if a.baseBranch != "" || a.baseSHA != "" || !errors.As(err, &cannot) {
			return nil, err
		}

		a.selection.Note = "Mutating everything: " + cannot.reason

		return a.git.GetAllGoFiles()
	}

	// Without a base that was named, a run with no change to go by is a first
	// look at the code, not a check of a change. Results are reused, so that
	// is cheap for code that has not changed since it was last run.
	if len(files) == 0 && a.baseBranch == "" && a.baseSHA == "" {
		a.selection.Note = "Mutating everything: no Go files changed since " + base

		return a.git.GetAllGoFiles()
	}

	a.selection = Selection{
		Base: base,
		Note: fmt.Sprintf("Mutating the Go files changed since %s (--incremental=false for all)", base),
	}

	return files, nil
}

// changedFiles returns the files changed since the base commit that was named,
// else since the default branch, and what they were compared with.
func (a *IncrementalAnalyzer) changedFiles() (files []string, base string, err error) {
	if !a.git.IsGitRepository() {
		return nil, "", &baseError{"not a git repository", "run without --base-branch and --base-sha to mutate everything"}
	}

	if a.baseSHA != "" {
		files, err = a.git.GetChangedFilesSince(a.baseSHA)

		return files, a.baseSHA, err
	}

	base, commit, err := a.git.MergeBase(a.baseBranch)
	if err != nil {
		return nil, "", err
	}

	files, err = a.git.changedGoFiles(context.Background(), commit)

	return files, base, err
}

// analyzeFile says whether filePath, a file of the scope, still exists.
func (a *IncrementalAnalyzer) analyzeFile(filePath string) FileAnalysisResult {
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		return FileAnalysisResult{FilePath: filePath, Reason: missingFileReason}
	}

	return FileAnalysisResult{FilePath: filePath, NeedsUpdate: true, Reason: inScopeReason}
}

// GetFilesNeedingUpdate returns the files of the scope that exist.
func (a *IncrementalAnalyzer) GetFilesNeedingUpdate() ([]string, error) {
	results, err := a.AnalyzeFiles()
	if err != nil {
		return nil, err
	}

	var files []string

	for _, result := range results {
		if result.NeedsUpdate {
			files = append(files, result.FilePath)
		}
	}

	return files, nil
}

// PrintAnalysisReport prints the files of the scope.
func (a *IncrementalAnalyzer) PrintAnalysisReport(results []FileAnalysisResult) {
	inScope := 0

	fmt.Println("Scope of the run")
	fmt.Println("================")

	for _, result := range results {
		if result.NeedsUpdate {
			inScope++

			fmt.Printf("+ %s\n", result.FilePath)
		} else {
			fmt.Printf("- %s - %s\n", result.FilePath, result.Reason)
		}
	}

	fmt.Printf("\nSummary: %d of %d files in scope\n", inScope, len(results))
}
