package execution

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-json/jsontext"
	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

// timeoutGrace is how long past its -test.timeout a test binary gets to dump
// its goroutines before it is killed. It is a variable so tests can shorten it.
var timeoutGrace = 3 * time.Second

// binaryRun describes one execution of a compiled test binary.
type binaryRun struct {
	// bin is the test binary and dir the package directory it runs in, as
	// "go test" would run it.
	bin, dir string
	// args are the test binary's flags, including any user-supplied timeout.
	args []string
	// command is what the flags of the run ask beyond args: -exec, -json and
	// the arguments of the tests' own (see buildflags.TestRun).
	command buildflags.TestRun
	// active is the value of GOMU_ACTIVE; empty leaves it unset.
	active string
	// record is the value of GOMU_RECORD; empty leaves it unset.
	record string
	// timeout limits the run; zero means no limit.
	timeout time.Duration
	// memory bounds what the Go runtime of the process may hold, in bytes;
	// zero sets no bound.
	memory int64
	// protectGitIndex keeps the tests from refreshing the Git index.
	protectGitIndex bool
	// temp gives the process a temporary directory of its own; nil leaves it
	// the one of gomu.
	temp *testTemp
}

// outcomeKind is what happened in a run of a test binary.
type outcomeKind int

const (
	outcomePassed outcomeKind = iota
	outcomeFailed
	// outcomeTimedOut is a run stopped at a limit of time or memory, or one
	// that would never have ended.
	outcomeTimedOut
	outcomeNoTests
	// outcomeInconclusive is a run that says nothing of the code that ran.
	outcomeInconclusive
)

// outcome is what a run of the tests of a package did.
type outcome struct {
	kind outcomeKind
	// why says which limit a run that timed out met, or why an inconclusive run
	// is one. It is empty for the others.
	why    string
	output string
	took   time.Duration
	exit   int
}

// result is what o says of the mutant that ran: passing tests let it survive,
// failing ones kill it.
func (o outcome) result() mutation.Result {
	res := mutation.Result{Status: mutation.StatusError, Error: o.why, Output: o.output, ExecutionTime: o.took.Milliseconds(), ExitCode: o.exit}

	switch o.kind {
	case outcomePassed:
		res.Status = mutation.StatusSurvived
	case outcomeFailed:
		res.Status = mutation.StatusKilled
	case outcomeTimedOut:
		res.Status = mutation.StatusTimedOut
	case outcomeNoTests:
		res.Error = errNoTestRan
	case outcomeInconclusive:
	}

	return res
}

// execute runs b under the flags of the run and judges it.
func (e *Engine) execute(ctx context.Context, b binaryRun) mutation.Result {
	b.command = e.testRun()
	b.protectGitIndex, b.temp = e.protectGitIndex, &e.temp

	return runTestBinary(ctx, b).result()
}

// testFlags returns the flags "go test" would run tests under: those of
// GOFLAGS that are about running them, then the given ones.
func (e *Engine) testFlags() []string {
	e.askGo()

	return slices.Concat(e.goFlags, e.testArgs)
}

// testRun is testFlags as they apply to a compiled test binary. Without -exec,
// the binary of another system runs through the go_GOOS_GOARCH_exec on PATH.
func (e *Engine) testRun() buildflags.TestRun {
	run := buildflags.Split(e.testFlags())
	if run.Exec == nil {
		run.Exec = e.crossExec
	}

	return run
}

// askGo asks "go env" once what "go test" would take from it.
func (e *Engine) askGo() {
	e.goEnvOnce.Do(func() {
		out, err := exec.Command("go", "env", "GOFLAGS", "GOOS", "GOARCH").Output()

		lines := strings.Split(string(out), "\n")
		if err != nil || len(lines) < 3 {
			e.warnf("Warning: the test flags of GOFLAGS are not applied, go env failed: %v\n", err)

			return
		}

		e.goFlags = buildflags.RunFlags(lines[0])

		if goos, goarch := lines[1], lines[2]; goos != runtime.GOOS || goarch != runtime.GOARCH {
			if path, err := exec.LookPath("go_" + goos + "_" + goarch + "_exec"); err == nil {
				e.crossExec = []string{path}
			}
		}
	})
}

// runTestBinary executes the test binary and reports what happened. The binary
// and everything it started are killed at the limit and when ctx ends.
func runTestBinary(ctx context.Context, run binaryRun) outcome {
	// As with go test, os.Exit(0) in a test is a failure.
	args := append([]string{"-test.paniconexit0"}, run.args...)

	limit := run.timeout

	// As with "go test", the deadline tests see is the limit itself, which for a
	// mutant is shorter than the package's, since its run is ended there.
	if limit > 0 && !buildflags.HasTestFlag(run.args, "timeout") {
		args = append(args, "-test.timeout="+limit.String())
	}

	runCtx := ctx

	if limit > 0 {
		// A binary with a timeout of its own reports it by itself first.
		var cancel context.CancelFunc

		runCtx, cancel = context.WithTimeout(ctx, limit+timeoutGrace)
		defer cancel()
	}

	// As "go test -json" has it, which converts what the binary prints.
	if run.command.JSON {
		args = append(args, "-test.v=test2json")
	}

	argv := slices.Concat(run.command.Exec, []string{run.bin}, args, run.command.Own)
	if run.command.JSON {
		argv = append([]string{"go", "tool", "test2json"}, argv...)
	}

	tempEnv, removeTemp := run.temp.env()
	defer removeTemp()

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = run.dir
	cmd.Env = append(testEnv(run.dir, run.active, run.record), tempEnv...)

	if run.protectGitIndex {
		cmd.Env = append(cmd.Env, buildflags.ProtectGitIndexEnv)
	}

	if run.memory > 0 {
		cmd.Env = append(cmd.Env, memoryEnv+"="+strconv.FormatInt(run.memory, 10))
	}

	isolate(cmd)

	start := time.Now()
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start)

	// Whatever the test left running dies with it.
	_ = killGroup(cmd)

	output := string(out)
	o := outcome{kind: outcomeInconclusive, output: output, took: elapsed}

	if cmd.ProcessState != nil {
		o.exit = cmd.ProcessState.ExitCode()
	}

	// test2json reports every nonzero exit of the test binary as a failure.
	crashed := o.exit == runtimeExitCode || run.command.JSON && err != nil

	switch {
	case ctx.Err() != nil:
		o.why = errInterrupted
	case errors.Is(runCtx.Err(), context.DeadlineExceeded),
		crashed && goTestTimedOut(output, run.command.JSON):
		o.kind, o.why, o.output = outcomeTimedOut, errTimedOut, ""
	case err != nil && overMemory(output):
		o.kind, o.why, o.output = outcomeTimedOut, ErrorMemoryLimit, ""
	case err == nil && strings.Contains(output, noTestsWarning):
		o.kind = outcomeNoTests
	case err == nil:
		o.kind = outcomePassed
	case cmd.ProcessState == nil:
		o.why = err.Error()
	case fromOutside(endingSignal(cmd.ProcessState)):
		o.why = killedFromOutside(endingSignal(cmd.ProcessState))
	case rejectedFlags(output, o.exit):
		// A test binary that refused its flags ran no test, so it cannot
		// have killed the mutant.
		o.why = err.Error()
	default:
		o.kind = outcomeFailed
	}

	return o
}

// goTestTimedOut reports whether the testing package's alarm caused the panic.
func goTestTimedOut(output string, jsonOutput bool) bool {
	const timeoutPanic = "panic: test timed out after "

	if !strings.Contains(output, timeoutPanic) {
		return false
	}

	if jsonOutput {
		var plain strings.Builder

		dec := jsontext.NewDecoder(strings.NewReader(output), jsonopt.Read)

		for {
			var event struct {
				Output string
			}
			if err := json.UnmarshalDecode(dec, &event); err != nil {
				break
			}

			plain.WriteString(event.Output)
		}

		output = plain.String()
	}

	_, output, _ = strings.Cut(output, timeoutPanic)
	_, stacks, _ := strings.Cut(output, "\ngoroutine ")
	panicking, _, _ := strings.Cut(stacks, "\n\ngoroutine ")

	return strings.Contains(panicking, "\ntesting.(*M).startAlarm.func1(")
}

// errTimedOut is the Error of a result whose tests ran out of time.
const errTimedOut = "Test execution timed out"

// runtimeExitCode is the status a Go program ends with when its runtime gives
// up on it. A test that fails ends with 1.
const runtimeExitCode = 2

// errNoTestRan is the Error of a result whose flags selected no test.
const errNoTestRan = "no test ran"

// noTestsWarning is what a test binary prints when its flags select no test.
const noTestsWarning = "testing: warning: no tests to run"

// testEnv returns the environment go test gives a test binary: the package
// directory as PWD, the go command's own directory first in PATH, and
// GOMU_ACTIVE and GOMU_RECORD set to active and record, or removed. No variable
// of gomu's inherited from an outer run must reach a test.
func testEnv(dir, active, record string) []string {
	env := cleanEnv(dir)

	if bin := goBinDir(); bin != "" {
		path := bin
		if old := os.Getenv("PATH"); old != "" {
			path += string(os.PathListSeparator) + old
		}

		env = append(withoutEnv(env, "PATH"), "PATH="+path)
	}

	if active != "" {
		env = append(env, schemata.EnvVar+"="+active)
	}

	if record != "" {
		env = append(env, schemata.EnvRecord+"="+record)
	}

	return env
}

// cleanEnv is the environment of a child that is not a test binary, running in
// dir: it must not see an outer GOMU_ACTIVE either. PWD is set because the go
// command trusts it to name the working directory, and the paths of an overlay
// must be spelled the way the caller spelled dir.
func cleanEnv(dir string) []string {
	env := os.Environ()
	for _, name := range []string{schemata.EnvVar, schemata.EnvRecord, memoryEnv, "PWD"} {
		env = withoutEnv(env, name)
	}

	return append(env, "PWD="+dir)
}

var (
	goBinOnce sync.Once
	goBin     string
)

// goBinDir returns $GOROOT/bin of the go command on PATH, or "".
func goBinDir() string {
	goBinOnce.Do(func() {
		out, err := exec.Command("go", "env", "GOROOT").Output()
		if err != nil {
			return
		}

		if root := strings.TrimSpace(string(out)); root != "" {
			goBin = filepath.Join(root, "bin")
		}
	})

	return goBin
}

// rejectedFlags reports whether output is the test binary's complaint about
// its command line, which it prints before running anything and answers with
// exit status 2.
func rejectedFlags(output string, exitCode int) bool {
	if exitCode != 2 {
		return false
	}

	for _, prefix := range []string{"flag provided but not defined", "invalid value ", "flag needs an argument"} {
		if strings.HasPrefix(output, prefix) {
			return true
		}
	}

	return false
}

// withoutEnv returns env without the variable name.
func withoutEnv(env []string, name string) []string {
	kept := make([]string, 0, len(env))

	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			kept = append(kept, kv)
		}
	}

	return kept
}
