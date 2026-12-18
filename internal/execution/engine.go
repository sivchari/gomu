// Package execution provides mutation testing execution functionality.
package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/mutation"
)

// Engine handles test execution using overlay-based mutation.
type Engine struct {
	overlay  *OverlayMutator
	testArgs []string
}

// New creates a new execution engine.
func New() (*Engine, error) {
	overlay, err := NewOverlayMutator()
	if err != nil {
		return nil, fmt.Errorf("failed to create overlay mutator: %w", err)
	}

	return &Engine{
		overlay: overlay,
	}, nil
}

// SetTestArgs sets the flags forwarded to "go test" (and, for the flags that
// go build also understands, the compile check that precedes it). Call it
// before RunMutations or RunMutationsWithOptions.
func (e *Engine) SetTestArgs(args []string) {
	e.testArgs = args
}

// Close cleans up the execution engine.
func (e *Engine) Close() error {
	if e.overlay != nil {
		return e.overlay.Cleanup()
	}

	return nil
}

// RunMutations executes tests for all mutants in parallel.
func (e *Engine) RunMutations(mutants []mutation.Mutant) ([]mutation.Result, error) {
	return e.RunMutationsWithOptions(mutants, 4, 30)
}

// RunMutationsWithOptions executes tests for all mutants in parallel with custom options.
func (e *Engine) RunMutationsWithOptions(mutants []mutation.Mutant, workers, timeout int) ([]mutation.Result, error) {
	return e.RunMutationsWithContext(context.Background(), mutants, workers, timeout)
}

// RunMutationsWithContext is RunMutationsWithOptions with cancellation.
//
// When ctx ends, every running go test process tree is killed and the mutants
// not yet finished are reported with StatusError.
func (e *Engine) RunMutationsWithContext(ctx context.Context, mutants []mutation.Mutant, workers, timeout int) ([]mutation.Result, error) {
	if len(mutants) == 0 {
		return nil, nil
	}

	results := make([]mutation.Result, len(mutants))
	resultsChan := make(chan indexedResult, len(mutants))

	var wg sync.WaitGroup

	semaphore := make(chan struct{}, workers)

	// Start workers - no file locks needed with overlay approach
	for i, mutant := range mutants {
		wg.Go(func() {
			semaphore <- struct{}{}

			defer func() { <-semaphore }()

			result := e.runSingleMutation(ctx, mutant, timeout)
			resultsChan <- indexedResult{index: i, result: result}
		})
	}

	go func() {
		wg.Wait()
		close(resultsChan)
	}()

	for indexedRes := range resultsChan {
		results[indexedRes.index] = indexedRes.result
	}

	return results, nil
}

// errCanceled is the Result.Error of a mutant that gomu stopped before it finished.
const errCanceled = "Test execution canceled"

type indexedResult struct {
	index  int
	result mutation.Result
}

// runSingleMutation executes tests for a single mutant using overlay.
func (e *Engine) runSingleMutation(ctx context.Context, mutant mutation.Mutant, timeout int) mutation.Result {
	result := mutation.Result{
		Mutant: mutant,
		Status: mutation.StatusError,
	}

	if ctx.Err() != nil {
		result.Error = errCanceled

		return result
	}

	// 1. Prepare mutation (create mutated file + overlay.json)
	mutCtx, err := e.overlay.PrepareMutation(mutant)
	if err != nil {
		result.Error = fmt.Sprintf("Failed to prepare mutation: %v", err)

		return result
	}

	defer func() {
		if cleanupErr := e.overlay.CleanupMutation(mutCtx); cleanupErr != nil {
			fmt.Printf("Warning: failed to cleanup mutation: %v\n", cleanupErr)
		}
	}()

	// 2. Check if the mutated code compiles using overlay
	if err := e.checkCompilationWithOverlay(ctx, mutCtx); err != nil {
		result.Status = mutation.StatusNotViable
		result.Error = fmt.Sprintf("Compilation failed: %v", err)
		result.Output = err.Error()

		return result
	}

	// 3. Run tests using overlay
	return e.runTestWithOverlay(ctx, mutCtx, mutant, timeout)
}

// checkCompilationWithOverlay verifies that the mutated code compiles using overlay.
// No timeout is applied because compilation always terminates; only ctx
// cancellation stops it early.
func (e *Engine) checkCompilationWithOverlay(ctx context.Context, mutCtx *MutationContext) error {
	compileDir := filepath.Dir(mutCtx.OriginalPath)

	// -o discards the binary so a package main does not write into the user's working tree.
	args := append([]string{"build", "-o", os.DevNull, "-overlay=" + mutCtx.OverlayPath}, buildflags.Build(e.testArgs)...)
	args = append(args, ".")

	cmd := newGoCommand(ctx, compileDir, mutCtx.GoTmpDir, args...)

	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("compilation error: %s", string(output))
	}

	return nil
}

// isTestBinaryFailure reports whether go test output shows that the test
// binary failed to build or set up, so no test was executed.
func isTestBinaryFailure(output string) bool {
	return strings.Contains(output, "[build failed]") || strings.Contains(output, "[setup failed]")
}

// goTestArgs builds the "go test" argv for one mutant run.
//
// -vet=off keeps go test's vet pass from rejecting a mutant (for example an
// emptied printf format string) before any test runs, which would be
// misreported as killed. Unmutated code is vetted by the project's own CI.
func goTestArgs(overlayPath string, extra []string) []string {
	args := append([]string{"test", "-overlay=" + overlayPath, "-vet=off"}, extra...)

	return append(args, ".")
}

// runTestWithOverlay runs tests using the overlay configuration.
func (e *Engine) runTestWithOverlay(parent context.Context, mutCtx *MutationContext, mutant mutation.Mutant, timeout int) mutation.Result {
	result := mutation.Result{
		Mutant: mutant,
		Status: mutation.StatusError,
	}

	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Second)
	defer cancel()

	// Get the directory containing the original file for running tests
	testDir := filepath.Dir(mutCtx.OriginalPath)

	cmd := newGoCommand(ctx, testDir, mutCtx.GoTmpDir, goTestArgs(mutCtx.OverlayPath, withTestTimeout(e.testArgs, timeout))...)

	output, err := cmd.CombinedOutput()

	// Analyze test results
	if parent.Err() != nil {
		result.Error = errCanceled

		return result
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.Status = mutation.StatusTimedOut
		result.Error = "Test execution timed out"

		return result
	}

	result.Output = string(output)

	exitedNonZero := cmd.ProcessState != nil && cmd.ProcessState.ExitCode() != 0

	switch {
	case err == nil:
		result.Status = mutation.StatusSurvived
	case !exitedNonZero:
		result.Error = err.Error()
	case isTestBinaryFailure(result.Output):
		// A test package that never built or set up ran no test, so it
		// cannot have killed the mutant.
		result.Error = err.Error()
	default:
		result.Status = mutation.StatusKilled
	}

	return result
}
