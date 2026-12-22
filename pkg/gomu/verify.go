package gomu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

// ErrTestsDoNotPass is wrapped by the error of a run in which the tests of a
// package do not pass on the original code. Such a run is not to be trusted,
// whatever its score.
var ErrTestsDoNotPass = errors.New("gomu: tests do not pass without any mutation")

// checkPackages makes sure the tests of the packages in dirs pass on the
// original code, running those the run has not seen.
func (e *Engine) checkPackages(ctx context.Context, dirs []string, opts *RunOptions) error {
	if err := e.executor.CheckPackages(ctx, dirs, opts.Workers, opts.Timeout); err != nil {
		return fmt.Errorf("mutation testing was interrupted: %w", err)
	}

	return nil
}

// failedOf reports whether the tests of the package of file do not pass.
func (e *Engine) failedOf(file string) bool {
	return e.executor.Failure(filepath.Dir(file)) != nil
}

// discardVerdicts turns every verdict of a package whose tests do not pass
// into an error, those taken over from an earlier run included, and returns how
// many of those there were. The stored results are left as they are: they hold
// again once the tests pass.
func (e *Engine) discardVerdicts(results []mutation.Result) int {
	discarded := 0

	for i, r := range results {
		failure := e.executor.Failure(filepath.Dir(r.Mutant.FilePath))
		if failure == nil || r.Status == mutation.StatusError {
			continue
		}

		if r.Reused {
			discarded++
		}

		results[i] = mutation.Result{
			Mutant: r.Mutant,
			Status: mutation.StatusError,
			Error:  fmt.Sprintf("the tests of the package do not pass without any mutation (tests %s)", failure.Kind),
			Engine: r.Engine,
		}
	}

	return discarded
}

// packageFailures describes the packages whose tests do not pass, naming them
// relative to the working directory. timeout is the --timeout of the run, in
// seconds.
func packageFailures(failures []execution.PackageFailure, timeout int) []report.PackageFailure {
	wd, _ := os.Getwd()
	if resolved, err := filepath.EvalSymlinks(wd); err == nil {
		wd = resolved
	}

	out := make([]report.PackageFailure, len(failures))

	for i, f := range failures {
		reason := "tests " + string(f.Kind)
		if f.Kind == execution.FailureTimeout {
			reason += fmt.Sprintf(" of %ds; if they need longer, pass --timeout=%d or more", timeout, 2*timeout)
		}

		out[i] = report.PackageFailure{Package: displayDir(wd, f.Dir), Reason: reason, Output: f.Excerpt}
	}

	return out
}

// displayDir writes dir the way it is given to the go command from wd.
func displayDir(wd, dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}

	rel, err := filepath.Rel(wd, dir)

	switch {
	case wd == "" || err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)):
		return dir
	case rel == ".":
		return "."
	}

	return "./" + filepath.ToSlash(rel)
}

// writePackageFailures says which packages could not be tested, and why.
func writePackageFailures(w io.Writer, failures []report.PackageFailure) {
	if len(failures) == 0 {
		return
	}

	fmt.Fprintf(w, "\nTests do not pass without any mutation in %d package(s); their mutants were not tested:\n", len(failures))

	for _, f := range failures {
		fmt.Fprintf(w, "\n  %s: %s\n", f.Package, f.Reason)

		if f.Output == "" {
			continue
		}

		for line := range strings.SplitSeq(f.Output, "\n") {
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
}

// packagesError is the error of a run with the given failures, or nil when
// there are none.
func packagesError(failures []report.PackageFailure) error {
	if len(failures) == 0 {
		return nil
	}

	names := make([]string, len(failures))
	for i, f := range failures {
		names[i] = f.Package
	}

	return fmt.Errorf("%w in %s", ErrTestsDoNotPass, strings.Join(names, ", "))
}

// dirSet collects package directories.
type dirSet map[string]bool

// add records the directory of file.
func (s dirSet) add(file string) { s[filepath.Dir(file)] = true }

// sorted returns the directories in order.
func (s dirSet) sorted() []string { return slices.Sorted(maps.Keys(s)) }

// fullyReused returns the directories of the packages of the plan none of whose
// mutants has to run, so that no run sees their baseline.
func (plan *reusePlan) fullyReused() []string {
	dirs := make(dirSet)

	for _, p := range plan.packages {
		if p.pending == 0 {
			dirs.add(plan.mutants[p.members[0]].FilePath)
		}
	}

	return dirs.sorted()
}
