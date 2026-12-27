// Package execution provides mutation testing execution functionality.
package execution

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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
	checkMu sync.Mutex

	// judgeDir, when set, is the directory whose tests judge the mutants instead
	// of those of their own package (see RunImporter).
	judgeDir string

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

	// testTimeoutMargin is added to the limit of a "go test" run to form the
	// -timeout of a test binary that needs one, so that the run is killed at
	// the limit first.
	testTimeoutMargin = 10 * time.Second
)

// errInterrupted is the Error of a result whose run was cut short because the
// run as a whole was cancelled.
const errInterrupted = "interrupted"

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
// -failfast stops at the first failing test: that is all it takes to kill a
// mutant.
func goTestArgs(overlayPath string, extra []string) []string {
	args := append([]string{"test", "-overlay=" + overlayPath, "-vet=off", "-failfast"}, extra...)

	return append(args, ".")
}

// runTest runs "go test" on mutCtx's overlay. The go command, the test binary
// it starts and that binary's children are killed at the timeout and when
// parent ends.
func (e *Engine) runTest(parent context.Context, mutCtx *MutationContext, mutant mutation.Mutant, timeout time.Duration) mutation.Result {
	dir := cmp.Or(e.judgeDir, filepath.Dir(mutCtx.OriginalPath))

	overlayPath, env, err := e.boundOverlay(dir, mutCtx)
	if err != nil {
		return mutation.Result{Mutant: mutant, Status: mutation.StatusError, Error: err.Error(), Engine: string(ModeOverlay)}
	}

	var result mutation.Result

	s := e.isolationOf(dir)
	args, ok := buildflags.TestBinary(e.testArgs)

	switch {
	case s != nil && s.pool != nil && ok:
		result = e.testInCopy(parent, dir, overlayPath, mutCtx.MutantDir, args, timeout)
	case s != nil:
		release := s.acquire()
		defer release()

		fallthrough
	default:
		defer e.gate.acquire(e.memoryBound(dir))()
		defer e.timing.Start("go test mutant")()

		result = e.goTest(parent, dir, goTestArgs(overlayPath, e.testArgs), timeout, env...)
	}

	result.Mutant = mutant

	return result
}

// testInCopy is goTest for a package whose tests run in copies of the module:
// the test binary is built with the overlay in the source directory, as go test
// builds it, and then run in a copy.
func (e *Engine) testInCopy(parent context.Context, dir, overlayPath, stage string, args []string, timeout time.Duration) mutation.Result {
	result := mutation.Result{Status: mutation.StatusError, Engine: string(ModeOverlay)}

	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	start := time.Now()
	built := e.timing.Start("overlay build")
	bin, output, err := e.compileTests(ctx, dir, overlayPath, stage)

	built()

	result.ExecutionTime = time.Since(start).Milliseconds()

	switch {
	case parent.Err() != nil:
		result.Error = errInterrupted
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		result.Status = mutation.StatusTimedOut
		result.Error = errTimedOut
	case err != nil && killedToolSignal(output) != "":
		result.Error = killedFromOutside(killedToolSignal(output))
		result.Output = output
	case err != nil:
		// The mark go test puts on a package whose test binary did not build.
		result.Error = err.Error()
		result.Output = output + "[build failed]\n"
	case bin == "":
		result.Status = mutation.StatusSurvived
		result.Output = "no test files"
	default:
		result = e.inPackage(dir, func(at string) mutation.Result {
			defer e.timing.Start("overlay mutant")()

			return runTestBinary(parent, binaryRun{
				bin:        bin,
				dir:        at,
				args:       args,
				timeout:    timeout,
				ownTimeout: buildflags.HasTestFlag(e.testArgs, "timeout"),
				deadline:   e.readsDeadline(dir),
				memory:     e.memoryBound(dir),
				temp:       &e.temp,
			})
		})
		result.Engine = string(ModeOverlay)
	}

	return result
}

// compileTests builds in stage, with the overlay at overlayPath if there is
// one, the test binary of the package in dir. It returns an empty path for a
// package without tests, and the output of the go command when it fails.
func (e *Engine) compileTests(ctx context.Context, dir, overlayPath, stage string) (bin, output string, err error) {
	bin = filepath.Join(stage, "package.test")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}

	// "go test" links the binaries it throws away without symbols and debug
	// information, and -c alone keeps them. A -ldflags of the user's comes
	// later and replaces this one.
	args := []string{"test", "-c", "-o", bin, "-vet=off", "-ldflags=-s -w"}
	if overlayPath != "" {
		args = append(args, "-overlay="+overlayPath)
	}

	args = append(append(args, buildflags.Build(e.testArgs)...), ".")

	if out, err := e.goCommand(ctx, dir, args).CombinedOutput(); err != nil {
		return "", string(out), fmt.Errorf("failed to build the tests: %w", err)
	}

	if _, err := os.Stat(bin); err != nil {
		// "go test -c" writes no binary for a package without tests; any
		// other error means the build's outcome is unknown.
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", nil
		}

		return "", "", fmt.Errorf("failed to find the test binary: %w", err)
	}

	return bin, "", nil
}

// boundOverlay returns the overlay and the environment that run the mutant of
// mutCtx, a mutant of the package in dir, with its memory bounded. The compile
// check keeps the overlay of mutCtx, which holds the mutant alone.
func (e *Engine) boundOverlay(dir string, mutCtx *MutationContext) (string, []string, error) {
	bound := e.memoryBound(dir)
	if bound <= 0 {
		return mutCtx.OverlayPath, nil, nil
	}

	path, staged, err := memoryOverlay(dir, mutCtx.OriginalPath, mutCtx.MutantDir)
	if err != nil || path == "" {
		return mutCtx.OverlayPath, nil, err
	}

	overlayPath := filepath.Join(mutCtx.MutantDir, "overlay_bounded.json")
	if err := writeOverlay(overlayPath, map[string]string{mutCtx.OriginalPath: mutCtx.MutatedPath, path: staged}); err != nil {
		return "", nil, err
	}

	return overlayPath, []string{memoryEnv + "=" + strconv.FormatInt(bound, 10)}, nil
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

// goTest runs the go command with args in dir and classifies the outcome the
// way a mutant's run is judged: success is SURVIVED, a failing test KILLED, a
// run that exceeds timeout TIMED_OUT, and a package whose tests did not build
// or did not run ERROR. env is added to the environment.
func (e *Engine) goTest(parent context.Context, dir string, args []string, timeout time.Duration, env ...string) mutation.Result {
	result := mutation.Result{
		Status: mutation.StatusError,
		Engine: string(ModeOverlay),
	}

	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	// The run is killed at the timeout, so the test binary gets none of its
	// own: it would keep the runtime from seeing a deadlock. Tests that ask for
	// their deadline need one.
	if len(args) > 0 && args[0] == "test" && !buildflags.HasTestFlag(e.testArgs, "timeout") {
		flag := "0"
		if e.readsDeadline(dir) {
			flag = (timeout + testTimeoutMargin).String()
		}

		args = slices.Insert(slices.Clone(args), 1, "-timeout="+flag)
	}

	tempEnv, removeTemp := e.temp.env()
	defer removeTemp()

	cmd := e.goCommand(ctx, dir, args)
	cmd.Env = append(append(append(cmd.Env, env...), tempEnv...), cpuBound(timeout))

	start := time.Now()
	output, err := cmd.CombinedOutput()
	result.ExecutionTime = time.Since(start).Milliseconds()

	_ = killGroup(cmd)

	// Analyze test results
	if parent.Err() != nil {
		result.Error = errInterrupted

		return result
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.Status = mutation.StatusTimedOut
		result.Error = errTimedOut

		return result
	}

	result.Output = string(output)

	exitedNonZero := cmd.ProcessState != nil && cmd.ProcessState.ExitCode() != 0

	// The go command reports the signal that ended its test binary, and can be
	// ended by one itself.
	signal := endingSignal(cmd.ProcessState)
	if signal == "" && exitedNonZero {
		signal = reportedSignal(result.Output)
	}

	switch {
	case exitedNonZero && overMemory(result.Output):
		result.Status = mutation.StatusTimedOut
		result.Error = ErrorMemoryLimit
		result.Output = ""
	case exitedNonZero && deadlocked(result.Output) && strings.Contains(result.Output, "\nexit status "+strconv.Itoa(runtimeExitCode)+"\n"):
		result.Status = mutation.StatusTimedOut
		result.Error = errDeadlock
	case err == nil && strings.Contains(result.Output, "[no tests to run]"):
		result.Error = errNoTestRan
	case err == nil:
		result.Status = mutation.StatusSurvived
	case fromOutside(signal):
		result.Error = killedFromOutside(signal)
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
