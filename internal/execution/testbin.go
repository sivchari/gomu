package execution

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sivchari/gomu/internal/buildflags"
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
	// args are the test binary's flags, without -test.timeout.
	args []string
	// active is the value of GOMU_ACTIVE; empty leaves it unset.
	active string
	// record is the value of GOMU_RECORD; empty leaves it unset.
	record string
	// timeout limits the run; zero means no limit.
	timeout time.Duration
	// ownTimeout is set when the user's flags already carry -timeout.
	ownTimeout bool
	// deadline passes timeout on as -test.timeout, for tests that ask
	// t.Deadline for it. The timer of the flag keeps the runtime from seeing a
	// deadlock, so the other runs are only killed at the limit.
	deadline bool
	// memory bounds what the Go runtime of the process may hold, in bytes;
	// zero sets no bound.
	memory int64
	// protectGitIndex keeps the tests from refreshing the Git index.
	protectGitIndex bool
	// temp gives the process a temporary directory of its own; nil leaves it
	// the one of gomu.
	temp *testTemp
}

// runTestBinary executes the test binary and reports how the mutant fared the
// way "go test" would have: success is SURVIVED, a failing test (or a crash)
// KILLED, a run that exceeds the limit or deadlocks TIMED_OUT, and a binary
// that could not run its tests or that was ended from outside ERROR. The binary
// and everything it started are killed at the limit and when ctx ends.
func runTestBinary(ctx context.Context, run binaryRun) mutation.Result {
	// What go test adds on its own: os.Exit(0) in a test is a failure, and the
	// first failing test ends the run, since a killed mutant needs only one.
	args := append([]string{"-test.paniconexit0", "-test.failfast"}, run.args...)

	limit := run.timeout

	flagged := limit > 0 && run.deadline && !run.ownTimeout
	if flagged {
		args = append(args, "-test.timeout="+limit.String())
	}

	runCtx := ctx

	if limit > 0 {
		// A binary with a timeout of its own reports it by itself first.
		kill := limit
		if flagged || run.ownTimeout {
			kill += timeoutGrace
		}

		var cancel context.CancelFunc

		runCtx, cancel = context.WithTimeout(ctx, kill)
		defer cancel()
	}

	tempEnv, removeTemp := run.temp.env()
	defer removeTemp()

	cmd := exec.CommandContext(runCtx, run.bin, args...)
	cmd.Dir = run.dir
	cmd.Env = append(testEnv(run.dir, run.active, run.record), tempEnv...)

	if run.protectGitIndex {
		cmd.Env = append(cmd.Env, buildflags.ProtectGitIndexEnv)
	}

	if run.memory > 0 {
		cmd.Env = append(cmd.Env, memoryEnv+"="+strconv.FormatInt(run.memory, 10))
	}

	if limit > 0 {
		cmd.Env = append(cmd.Env, cpuBound(limit))
	}

	isolate(cmd)

	start := time.Now()
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start)

	// Whatever the test left running dies with it.
	_ = killGroup(cmd)

	result := mutation.Result{
		Status:        mutation.StatusError,
		Output:        string(out),
		ExecutionTime: elapsed.Milliseconds(),
	}

	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}

	output := result.Output

	switch {
	case ctx.Err() != nil:
		result.Error = errInterrupted
	case errors.Is(runCtx.Err(), context.DeadlineExceeded),
		flagged && strings.Contains(output, "panic: test timed out after"):
		result.Status = mutation.StatusTimedOut
		result.Error = errTimedOut
		result.Output = ""
	case cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == runtimeExitCode && deadlocked(output):
		// Nothing could ever wake the tests, which the timeout would have
		// found out much later. The output says where each goroutine waits.
		result.Status = mutation.StatusTimedOut
		result.Error = errDeadlock
	case err != nil && overMemory(output):
		result.Status = mutation.StatusTimedOut
		result.Error = ErrorMemoryLimit
		result.Output = ""
	case cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == schemata.LoopExitCode && strings.Contains(output, schemata.LoopMessage):
		// The runtime of the mutant's site counted its passes and stopped
		// the run, which is what the timeout would have done much later.
		result.Status = mutation.StatusTimedOut
		result.Error = "The mutated code ran in a loop"
		result.Output = ""
	case err == nil && strings.Contains(output, noTestsWarning):
		result.Error = errNoTestRan
	case err == nil:
		result.Status = mutation.StatusSurvived
	case cmd.ProcessState == nil:
		result.Error = err.Error()
	case fromOutside(endingSignal(cmd.ProcessState)):
		result.Error = killedFromOutside(endingSignal(cmd.ProcessState))
	case rejectedFlags(output, cmd.ProcessState.ExitCode()):
		// A test binary that refused its flags ran no test, so it cannot
		// have killed the mutant.
		result.Error = err.Error()
	default:
		result.Status = mutation.StatusKilled
	}

	return result
}

// errTimedOut is the Error of a result whose tests ran out of time.
const errTimedOut = "Test execution timed out"

// errDeadlock is the Error of a result, of status TIMED_OUT, whose goroutines
// were all asleep.
const errDeadlock = "Test execution deadlocked"

// runtimeExitCode is the status a Go program ends with when its runtime gives
// up on it. A test that fails ends with 1.
const runtimeExitCode = 2

// deadlocked reports whether a line of output is the runtime's report of a
// deadlock.
func deadlocked(output string) bool {
	return strings.Contains("\n"+output, "\nfatal error: all goroutines are asleep - deadlock!\n")
}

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
	for _, name := range []string{schemata.EnvVar, schemata.EnvRecord, memoryEnv, cpuEnv, "PWD"} {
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
