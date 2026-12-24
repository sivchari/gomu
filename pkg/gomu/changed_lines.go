package gomu

import (
	"fmt"
	"sort"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// noChangedLineMutants starts the line that says a changed-lines run has
// nothing to test.
const noChangedLineMutants = "No mutants selected from changed lines; skipped"

func (e *Engine) discoverChangedLines(path string, opts *RunOptions, ignore analysis.IgnoreParser) ([]analysis.FileAnalysisResult, []string, map[string][]analysis.LineRange, error) {
	dir := scopeDir(path)

	done := e.timing.Start("load")
	buildCtx, err := e.loadBuildContext(dir, opts)

	done()

	if err != nil {
		return nil, nil, nil, err
	}

	git := analysis.NewGitIntegration(dir)
	git.SetScope(e.scope)
	git.SetIgnoreParser(ignore)
	git.SetIncludeGenerated(opts.IncludeGenerated)
	git.SetBuildContext(buildCtx)

	done = e.timing.Start("diff")
	ranges, err := git.GetChangedLines(opts.BaseBranch, opts.BaseSHA, opts.comparesWorkingTree())

	done()

	if err != nil {
		return nil, nil, nil, fmt.Errorf("discover changed lines: %w", err)
	}

	base := git.ComparedBase()
	e.comparedBase = base
	e.nothingSelected = fmt.Sprintf("%s (compared with %s)", noChangedLineMutants, base)

	if len(ranges) == 0 {
		// Which mutants a changed test decides differently is not known without
		// running them, so a change of tests alone selects nothing.
		testsChanged, err := git.TestsChanged()
		if err != nil {
			return nil, nil, nil, fmt.Errorf("compare test files: %w", err)
		}

		if testsChanged {
			e.nothingSelected = fmt.Sprintf("%s (since %s tests changed but no line to mutate; run without --changed-lines to test their packages)", noChangedLineMutants, base)
		}
	} else {
		fmt.Fprintf(e.stdout(), "Mutating the lines changed since %s\n", base)
	}

	files := make([]string, 0, len(ranges))
	for file := range ranges {
		files = append(files, file)
	}

	sort.Strings(files)

	results := make([]analysis.FileAnalysisResult, 0, len(files))
	for _, file := range files {
		results = append(results, analysis.FileAnalysisResult{FilePath: file, NeedsUpdate: true, Reason: "Changed lines"})
	}

	return results, files, ranges, nil
}

// generateSelected generates the mutants of file, keeping only those that
// ranges select, and also returns the mutants a run of the whole file would
// have. A nil ranges keeps them all. Filtering after generation retains the
// identities and order of a full run.
func (e *Engine) generateSelected(file string, ranges map[string][]analysis.LineRange) (mutation.Generation, []mutation.Mutant, error) {
	generation, err := e.mutator.Generate(file)
	if err != nil {
		return generation, nil, fmt.Errorf("generate mutants: %w", err)
	}

	all := generation.Mutants

	if ranges != nil {
		generation.Mutants = selectLines(generation.Mutants, ranges[file])
		generation.Skipped = selectLines(generation.Skipped, ranges[file])
		generation.Ignored = selectLines(generation.Ignored, ranges[file])
	}

	return generation, all, nil
}

// dropOutdated removes the stored results of the files in current whose mutants
// a run of the whole file would not have any more. A run of whole files drops
// them by replacing the file's results, which a partial run does not.
func (e *Engine) dropOutdated(current map[string][]mutation.Mutant, opts *RunOptions) {
	if e.store == nil || len(current) == 0 {
		return
	}

	ids := make(map[string]bool)

	for _, mutants := range current {
		for _, m := range mutants {
			ids[m.ID] = true
		}
	}

	var gone []string

	for _, entry := range e.store.Entries() {
		// The minimal set says nothing about an entry of the full one.
		if _, ok := current[entry.File]; ok && !ids[entry.ID] && (opts.AllMutants || entry.MinimalSet) {
			gone = append(gone, entry.ID)
		}
	}

	if len(gone) > 0 {
		e.store.Drop(gone)
		e.saveStore(opts.Verbose)
	}
}

// selectLines returns the mutants whose generating node overlaps one of ranges.
func selectLines(mutants []mutation.Mutant, ranges []analysis.LineRange) []mutation.Mutant {
	selected := make([]mutation.Mutant, 0, len(mutants))

	for _, m := range mutants {
		for _, r := range ranges {
			if selectChangedSpan(&m, r) {
				selected = append(selected, m)

				break
			}
		}
	}

	return selected
}

// selectChangedSpan reports whether a generating node of m overlaps r, and
// makes the matching one the span of m: a mutant that stands for several
// merged ones has several, and the dry run shows the one the diff touches.
// The identity and the application position of m stay.
func selectChangedSpan(m *mutation.Mutant, r analysis.LineRange) bool {
	if m.SelectionStartLine <= r.End && r.Start <= m.SelectionEndLine {
		return true
	}

	for _, span := range m.SelectionAlternatives {
		if span.Start <= r.End && r.Start <= span.End {
			m.SelectionStartLine, m.SelectionEndLine = span.Start, span.End

			return true
		}
	}

	return false
}

// comparesWorkingTree reports whether the changed lines of the run are those of
// the files on disk. As for the selection of files, a base commit that is named
// means commits only, unless the files on disk are asked for.
func (o *RunOptions) comparesWorkingTree() bool {
	return o.ChangedLines && (o.BaseSHA == "" || o.onDisk)
}
