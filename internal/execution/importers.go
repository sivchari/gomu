package execution

import (
	"context"
	"maps"

	"github.com/sivchari/gomu/internal/mutation"
)

// Warnf writes a warning of a run where those of the engine go.
func (e *Engine) Warnf(format string, args ...any) { e.warnf(format, args...) }

// CheckImporters is CheckPackages for the tests of packages that judge mutants of
// what they import. It returns why those of dirs that do not pass do not, by
// directory. Such a failure is not one of the run: Failures does not report it.
func (e *Engine) CheckImporters(ctx context.Context, dirs []string, workers, timeout int) (map[string]*PackageFailure, error) {
	checked := e.checked
	e.checked = maps.Clone(checked)

	defer func() { e.checked = checked }()

	if err := e.CheckPackages(ctx, dirs, workers, timeout); err != nil {
		return nil, err
	}

	failed := make(map[string]*PackageFailure)

	for _, dir := range dirs {
		if f := e.Failure(dir); f != nil {
			failed[dir] = f
		}
	}

	return failed, nil
}

// RunImporter is RunAll judged by the tests of the package in dir, which imports
// that of the mutants, in place of the mutated package's own. The mutants are of
// one package. When the tests of dir do not pass without a mutation it returns
// why, and the results say nothing about the mutants.
//
// Such a failure is not one of the run: Failures does not report it.
func (e *Engine) RunImporter(ctx context.Context, dir string, mutants []mutation.Mutant, workers, timeout int) ([]mutation.Result, *PackageFailure, error) {
	if failure := e.Failure(dir); failure != nil {
		return nil, failure, nil
	}

	// What the engine was told of the mutated packages says nothing of these
	// runs. The overlay engine that verifies results runs the own tests.
	checked, tracked, killers, optional, verify := e.checked, e.tracked, e.priorKillers, e.baselineOptional, e.verify
	e.checked, e.tracked, e.priorKillers, e.baselineOptional, e.verify = map[string]*PackageFailure{}, nil, nil, nil, 0
	e.judgeDir = dir

	defer func() {
		e.checked, e.tracked, e.priorKillers, e.baselineOptional, e.verify = checked, tracked, killers, optional, verify
		e.judgeDir = ""
	}()

	results, err := e.RunAll(ctx, mutants, workers, timeout, nil)

	return results, e.Failure(dir), err
}
