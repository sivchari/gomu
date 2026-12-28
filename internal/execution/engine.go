// Package execution provides mutation testing execution functionality.
package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/compilecheck"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/tempdir"
	"github.com/sivchari/gomu/internal/timing"
)

// Engine runs the tests of mutants, either by building each package once with
// every mutant switchable at run time (schemata) or by building one program per
// mutant through the go command's overlay.
type Engine struct {
	overlay  *OverlayMutator
	testArgs []string
	checker  *compilecheck.Checker
	bc       *analysis.BuildContext
	// goFlags are the test flags of GOFLAGS, and crossExec runs the binaries of
	// another system (see askGo).
	goEnvOnce sync.Once
	goFlags   []string
	crossExec []string

	mode   Mode
	verify int
	// protectGitIndex keeps child processes from refreshing the Git index.
	protectGitIndex bool
	warn            io.Writer
	note            io.Writer
	warnMu          sync.Mutex
	stats           statsCounters
	// selectTests makes a mutant run only against the tests that run its code.
	selectTests bool
	// priorKillers maps the ID of a mutant to the test that killed it in an
	// earlier run, which is run first.
	priorKillers map[string]string
	// tracked maps a package directory to its test files; the functions of
	// these packages are recorded.
	tracked map[string][]string
	// baselineOptional are the package directories whose mutants their killers
	// may decide alone (see SetBaselineOptional).
	baselineOptional map[string]bool
	copies           copies
	// temp holds the temporary directories of the test processes.
	temp testTemp
	// gate bounds the memory of the test processes that run at once.
	gate *memoryGate
	// timing records where the time of a run goes; nil records nothing.
	timing *timing.Recorder
	// memory maps a package directory to the int64 bound on the memory of the
	// runs of its mutants, which its baseline finds (see measureMemory).
	memory sync.Map
	// deadlines maps a package directory to whether its tests may ask for
	// their deadline (see readsDeadline).
	deadlines sync.Map

	// checked maps each package directory whose tests have run on the original
	// code to why they did not pass, or to nil.
	checked map[string]*PackageFailure
	// reads holds what the passing runs of the tests of packages read (see
	// Reads).
	reads   map[string]analysis.TestReads
	seen    map[string]*seen // by package directory, guarded by checkMu
	checkMu sync.Mutex

	// overlayRun runs one mutant through its own overlay; tests replace it.
	overlayRun func(ctx context.Context, m mutation.Mutant, timeout time.Duration) mutation.Result
}

// New creates a new execution engine, and removes what a gomu that was killed
// left in the temporary directory.
func New() (*Engine, error) {
	tempdir.Sweep(os.TempDir())

	if parent := testTempParent(); parent != os.TempDir() {
		tempdir.Sweep(parent)
	}

	overlay, err := NewOverlayMutator()
	if err != nil {
		return nil, fmt.Errorf("failed to create overlay mutator: %w", err)
	}

	return &Engine{
		overlay:     overlay,
		mode:        ModeSchemata,
		warn:        os.Stderr,
		selectTests: true,
		checked:     make(map[string]*PackageFailure),
		reads:       make(map[string]analysis.TestReads),
		seen:        make(map[string]*seen),
		gate:        newMemoryGate(physicalMemory()),
	}, nil
}

// SetTestArgs sets the flags forwarded to "go test" (and, for the flags that
// go build also understands, the compile check that precedes it). Call it
// before RunMutations or RunMutationsWithOptions.
func (e *Engine) SetTestArgs(args []string) {
	e.testArgs = args
}

// SetProtectGitIndex suppresses optional Git index refreshes in child processes.
func (e *Engine) SetProtectGitIndex(protect bool) {
	e.protectGitIndex = protect
}

// SetCompileChecker lets the engine reject a mutant that does not compile
// without starting the go command. Without a checker, or for a file the
// checker cannot judge, every mutant is compiled with "go build" first.
func (e *Engine) SetCompileChecker(c *compilecheck.Checker) {
	e.checker = c
}

// SetBuildContext gives the engine the type-checked packages of the run. It
// serves the compile check and, in schemata mode, the rewriting of packages.
// Without it every mutant is compiled by the go command, one at a time.
func (e *Engine) SetBuildContext(bc *analysis.BuildContext) {
	e.bc = bc
	e.checker = compilecheck.New(bc)
}

// SetTiming makes runs record in r what they spend their time on.
func (e *Engine) SetTiming(r *timing.Recorder) {
	e.timing = r
}

// Close cleans up the execution engine.
func (e *Engine) Close() error {
	e.removeCopies()

	err := e.temp.remove()

	if e.overlay != nil {
		err = errors.Join(e.overlay.Cleanup(), err)
	}

	return err
}

// RunMutations executes tests for all mutants in parallel.
func (e *Engine) RunMutations(mutants []mutation.Mutant) ([]mutation.Result, error) {
	return e.RunMutationsWithOptions(mutants, 4, 30)
}

// RunMutationsWithOptions executes tests for all mutants in parallel with custom options.
func (e *Engine) RunMutationsWithOptions(mutants []mutation.Mutant, workers, timeout int) ([]mutation.Result, error) {
	return e.RunAll(context.Background(), mutants, workers, timeout, nil)
}

// runSingleMutation executes tests for a single mutant using overlay.
func (e *Engine) runSingleMutation(mutant mutation.Mutant, timeout int) mutation.Result {
	return e.runMutation(context.Background(), mutant, time.Duration(timeout)*time.Second, nil)
}

// runMutation builds and tests mutant with its own overlay. A verdict from an
// earlier compile check of the same mutant may be passed in to avoid repeating
// it.
func (e *Engine) runMutation(ctx context.Context, mutant mutation.Mutant, timeout time.Duration, known *compilecheck.Result) mutation.Result {
	result := mutation.Result{
		Mutant: mutant,
		Status: mutation.StatusError,
		Engine: string(ModeOverlay),
	}

	// 1. Build the mutated source in memory
	originalPath, mutated, err := e.overlay.MutatedSource(mutant)
	if err != nil {
		result.Error = fmt.Sprintf("Failed to prepare mutation: %v", err)

		return result
	}

	// 2. Check that it compiles. go/types answers for most mutants, so the go
	// command is started only for the files it cannot judge.
	verdict := compilecheck.Result{Verdict: compilecheck.Unknown}

	switch {
	case known != nil:
		verdict = *known
	case e.checker != nil:
		verdict = e.checker.Check(originalPath, mutated)
	}

	if verdict.Verdict == compilecheck.Fails {
		return notViable(result, verdict.Message)
	}

	// 3. Prepare mutation (create mutated file + overlay.json)
	mutCtx, err := e.overlay.StageMutation(mutant, originalPath, mutated)
	if err != nil {
		result.Error = fmt.Sprintf("Failed to prepare mutation: %v", err)

		return result
	}

	defer func() {
		if cleanupErr := e.overlay.CleanupMutation(mutCtx); cleanupErr != nil {
			fmt.Printf("Warning: failed to cleanup mutation: %v\n", cleanupErr)
		}
	}()

	if verdict.Verdict == compilecheck.Unknown {
		if err := e.checkCompilation(ctx, mutCtx); err != nil {
			return compileFailed(result, err)
		}
	}

	// 4. Run tests using overlay, with the memory of the test binary bounded
	result = e.runTest(ctx, mutCtx, mutant, timeout)

	// go/types accepts a few programs the compiler rejects. When go test then
	// reports that the test binary did not build, compile the package to tell
	// such a mutant from a test package that is broken for its own reasons.
	if verdict.Verdict == compilecheck.Compiles && result.Status == mutation.StatusError && isTestBinaryFailure(result.Output) {
		if err := e.checkCompilation(ctx, mutCtx); err != nil {
			return compileFailed(result, err)
		}
	}

	return result
}

// notViable marks result as a mutant that does not compile.
func notViable(result mutation.Result, output string) mutation.Result {
	result.Status = mutation.StatusNotViable
	result.Error = "Compilation failed: " + output
	result.Output = output

	return result
}

// checkCompilationWithOverlay verifies that the mutated code compiles using overlay.
// No timeout is applied because compilation always terminates.
func (e *Engine) checkCompilationWithOverlay(mutCtx *MutationContext) error {
	return e.checkCompilation(context.Background(), mutCtx)
}

// checkCompilation is checkCompilationWithOverlay that gives up when ctx ends.
// Its error wraps errCheckUndecided when the go command did not run to its end,
// because ctx ended, because it could not start or because it or one of its
// tools was killed from outside, by the OOM killer for example.
func (e *Engine) checkCompilation(ctx context.Context, mutCtx *MutationContext) error {
	compileDir := filepath.Dir(mutCtx.OriginalPath)

	// -o discards the binary so a package main does not write into the user's working tree.
	args := append([]string{"build", "-o", os.DevNull, "-overlay=" + mutCtx.OverlayPath}, buildflags.Build(e.testArgs)...)
	args = append(args, ".")

	cmd := e.goCommand(ctx, compileDir, args)

	done := e.timing.Start("go build check")
	output, err := cmd.CombinedOutput()

	done()

	if err == nil {
		return nil
	}

	signal := endingSignal(cmd.ProcessState)
	if signal == "" {
		signal = killedToolSignal(string(output))
	}

	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("%w: %s", errCheckUndecided, errInterrupted)
	case fromOutside(signal):
		return fmt.Errorf("%w: the compiler was ended from outside (signal: %s)", errCheckUndecided, signal)
	case cmd.ProcessState == nil:
		return fmt.Errorf("%w: %w", errCheckUndecided, err)
	}

	return fmt.Errorf("compilation error: %s", string(output))
}

const (
	// killDelay bounds how long Wait lingers on a pipe that a surviving
	// descendant still holds open after a command was killed.
	killDelay = 5 * time.Second

	// testTimeoutMargin is added to the limit of a run to form the CPU time its
	// process may take, so that the run is killed at the limit first.
	testTimeoutMargin = 10 * time.Second
)

// errInterrupted is the Error of a result whose run was cut short because the
// run as a whole was cancelled.
const errInterrupted = "interrupted"

// buildFailed marks the output of a build of tests that failed, as "go test"
// does.
const buildFailed = "[build failed]"

// isTestBinaryFailure reports whether the output shows that the test binary did
// not build, so no test was executed.
func isTestBinaryFailure(output string) bool {
	return strings.Contains(output, buildFailed)
}

// runTest builds the tests of mutCtx's overlay and runs them in a process of
// their own. The go command, the test binary and that binary's children are
// killed at the timeout and when parent ends.
func (e *Engine) runTest(parent context.Context, mutCtx *MutationContext, mutant mutation.Mutant, timeout time.Duration) mutation.Result {
	dir := filepath.Dir(mutCtx.OriginalPath)

	overlayPath, err := e.boundOverlay(dir, mutCtx)
	if err != nil {
		return mutation.Result{Mutant: mutant, Status: mutation.StatusError, Error: err.Error(), Engine: string(ModeOverlay)}
	}

	built := e.timing.Start("overlay build")
	start := time.Now()
	bin, result := e.buildTests(parent, dir, overlayPath, mutCtx.MutantDir, timeout)
	build := time.Since(start)

	built()

	if bin != "" {
		result = e.inPackage(dir, func(at string) mutation.Result {
			defer e.timing.Start("overlay mutant")()

			return e.execute(parent, dir, binaryRun{
				bin:     bin,
				dir:     at,
				args:    e.leaveOut(dir, "-test.skip=", e.testRun().Flags),
				timeout: timeout,
				memory:  e.memoryBound(dir),
			})
		})
		// The time of a mutant built on its own includes its build.
		result.ExecutionTime += build.Milliseconds()
	}

	result.Mutant, result.Engine = mutant, string(ModeOverlay)

	return result
}

// buildTests builds in stage, within timeout, the test binary of the package in
// dir with the overlay at overlayPath if there is one. Where there is no binary
// to run, it returns the empty path and what the tests of the package came to.
func (e *Engine) buildTests(parent context.Context, dir, overlayPath, stage string, timeout time.Duration) (string, mutation.Result) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	start := time.Now()
	bin, output, err := e.compileTests(ctx, dir, overlayPath, stage)
	o := outcome{kind: outcomeInconclusive, output: output, took: time.Since(start)}

	var exit *exec.ExitError

	signal := killedToolSignal(output)
	if errors.As(err, &exit) && fromOutside(endingSignal(exit.ProcessState)) {
		signal = endingSignal(exit.ProcessState)
	}

	switch {
	case parent.Err() != nil:
		o.why = errInterrupted
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		o.kind, o.why, o.output = outcomeTimedOut, errTimedOut, ""
	case err != nil && signal != "":
		o.why = killedFromOutside(signal)
	case err != nil:
		o.why, o.output = err.Error(), output+buildFailed+"\n"
	case bin == "":
		o.kind, o.output = outcomePassed, "no test files"
	default:
		return bin, mutation.Result{}
	}

	return "", o.result()
}

// compileTests builds in stage, with the overlay at overlayPath if there is
// one, the test binary of the package in dir. It returns an empty path for a
// package without tests, and the output of the go command when it fails.
func (e *Engine) compileTests(ctx context.Context, dir, overlayPath, stage string) (bin, output string, err error) {
	// Given a directory, "go test -c" names the binary itself, as "go test"
	// does. A test can read that name from os.Args[0].
	built := filepath.Join(stage, "built")

	// "go test" links the binaries it throws away without symbols and debug
	// information, and -c alone keeps them. A -ldflags of the user's comes
	// later and replaces this one.
	args := []string{"test", "-c", "-o", built + string(os.PathSeparator), "-vet=off", "-ldflags=-s -w"}
	if overlayPath != "" {
		args = append(args, "-overlay="+overlayPath)
	}

	args = append(args, buildflags.Build(e.testArgs)...)
	// The last -vet counts, so one of the user's replaces that above.
	if vet := e.testRun().Vet; vet != "" {
		args = append(args, "-vet="+vet)
	}

	if out, err := e.goCommand(ctx, dir, append(args, ".")).CombinedOutput(); err != nil {
		return "", string(out), err //nolint:wrapcheck // The callers say what was being built.
	}

	bin, err = builtBinary(built, runtime.GOOS)

	return bin, "", err
}

// boundOverlay returns the overlay that builds the mutant of mutCtx, a mutant
// of the package in dir, with the watcher that bounds its memory. The compile
// check keeps the overlay of mutCtx, which holds the mutant alone.
func (e *Engine) boundOverlay(dir string, mutCtx *MutationContext) (string, error) {
	if e.memoryBound(dir) <= 0 {
		return mutCtx.OverlayPath, nil
	}

	path, staged, err := memoryOverlay(dir, mutCtx.OriginalPath, mutCtx.MutantDir)
	if err != nil || path == "" {
		return mutCtx.OverlayPath, err
	}

	overlayPath := filepath.Join(mutCtx.MutantDir, "overlay_bounded.json")
	if err := writeOverlay(overlayPath, map[string]string{mutCtx.OriginalPath: mutCtx.MutatedPath, path: staged}); err != nil {
		return "", err
	}

	return overlayPath, nil
}

// goCommand returns the go command that runs args in dir. It is killed with
// everything it started when ctx ends. Its scratch space is kept under the
// engine's directory, since a killed go command cannot remove its own.
func (e *Engine) goCommand(ctx context.Context, dir string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = cleanEnv(dir)

	if e.protectGitIndex {
		cmd.Env = append(cmd.Env, buildflags.ProtectGitIndexEnv)
	}

	// The go command does not create GOTMPDIR, and an engine that was closed
	// is still usable.
	if tmp := e.overlay.goTmpDir(); os.MkdirAll(tmp, 0o750) == nil {
		cmd.Env = append(cmd.Env, "GOTMPDIR="+tmp)
	}

	isolate(cmd)

	return cmd
}
