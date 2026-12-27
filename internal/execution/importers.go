package execution

import (
	"context"

	"github.com/sivchari/gomu/internal/mutation"
)

// Warnf writes a warning of a run where those of the engine go.
func (e *Engine) Warnf(format string, args ...any) { e.warnf(format, args...) }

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
