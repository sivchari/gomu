package execution

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

// FailureKind says why the tests of a package do not pass on the original code.
// It reads after the word "tests".
type FailureKind string

// The ways the tests of a package do not pass.
const (
	FailureTests   FailureKind = "fail"
	FailureBuild   FailureKind = "do not build"
	FailureTimeout FailureKind = "exceed the time limit"
	FailureMemory  FailureKind = "exceed the memory limit"
	// FailureRun is a run whose outcome is unknown, for example because the go
	// command could not be started.
	FailureRun FailureKind = "cannot be run"
)

// PackageFailure is a package whose tests do not pass without any mutation, so
// that none of its mutants can be judged.
type PackageFailure struct {
	// Dir is the package directory.
	Dir  string
	Kind FailureKind
	// Excerpt is the first lines of the output that say what went wrong. It is
	// empty for a run that was cut off.
	Excerpt string
}

// ForgetPackages drops what earlier runs found about the tests of packages.
func (e *Engine) ForgetPackages() {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	clear(e.checked)
	e.deadlines.Clear()
}

// markPassed records that the tests of dir pass on the original code.
func (e *Engine) markPassed(dir string) {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	if _, known := e.checked[dir]; !known {
		e.checked[dir] = nil
	}
}

// markFailed records that the run base of the tests of dir did not pass.
func (e *Engine) markFailed(dir string, base mutation.Result) {
	failure := &PackageFailure{Dir: dir, Kind: failureKind(base), Excerpt: excerpt(base.Output)}

	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	e.checked[dir] = failure
}

// failureKind classifies a baseline run that did not pass.
func failureKind(base mutation.Result) FailureKind {
	switch {
	case base.Status == mutation.StatusTimedOut && base.Error == ErrorMemoryLimit:
		return FailureMemory
	case base.Status == mutation.StatusTimedOut && base.Error != errDeadlock:
		return FailureTimeout
	case base.Status == mutation.StatusKilled, base.Error == errDeadlock:
		return FailureTests
	case isTestBinaryFailure(base.Output):
		return FailureBuild
	}

	return FailureRun
}

// Failure returns why the tests of the package in dir do not pass on the
// original code, or nil when they pass or have not run.
func (e *Engine) Failure(dir string) *PackageFailure {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	return e.checked[filepath.Clean(dir)]
}

// Failures returns the packages whose tests do not pass on the original code,
// ordered by directory.
func (e *Engine) Failures() []PackageFailure {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	var failures []PackageFailure

	for _, dir := range slices.Sorted(maps.Keys(e.checked)) {
		if f := e.checked[dir]; f != nil {
			failures = append(failures, *f)
		}
	}

	return failures
}

// CheckPackages makes sure that the tests of each package directory in dirs
// pass on the original code. A package whose baseline a run has seen is not run
// again. The others run with "go test", so that Go's test cache answers for a
// package nothing has changed in.
//
// timeout is the limit of each run in seconds. Failures are read with Failure
// and Failures.
func (e *Engine) CheckPackages(ctx context.Context, dirs []string, workers, timeout int) error {
	sched := newScheduler()

	for _, dir := range dirs {
		dir = filepath.Clean(dir)

		e.checkMu.Lock()
		_, known := e.checked[dir]
		e.checkMu.Unlock()

		if known {
			continue
		}

		sched.submit(prioRun, func() {
			if ctx.Err() != nil {
				return
			}

			defer e.timing.Start("go test")()

			args := append([]string{"test", "-vet=off", "-failfast"}, e.testArgs...)
			base := e.goTest(ctx, dir, append(args, "."), time.Duration(timeout)*time.Second)

			switch {
			case ctx.Err() != nil:
			case base.Status == mutation.StatusSurvived, base.Error == errNoTestRan:
				// Flags that select no test of a package leave it untested,
				// which its mutants say, but nothing in it fails.
				e.markPassed(dir)
			default:
				e.markFailed(dir, base)
			}
		})
	}

	sched.run(workers)

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("interrupted: %w", err)
	}

	return nil
}

// excerptLines is the number of lines of output kept of a failed baseline.
const excerptLines = 10

// excerpt returns the lines of the output of a test run that say what went
// wrong: those from the first sign of a failure on, or else the last ones.
func excerpt(output string) string {
	lines := make([]string, 0, excerptLines)
	start := -1

	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "=== ") || strings.HasPrefix(trimmed, "--- PASS") {
			continue
		}

		if start < 0 && (strings.HasPrefix(trimmed, "--- FAIL") || strings.HasPrefix(trimmed, "panic:") ||
			strings.HasPrefix(trimmed, "fatal error:") || strings.HasPrefix(line, "# ")) {
			start = len(lines)
		}

		lines = append(lines, strings.TrimRight(line, "\r"))
	}

	if start < 0 {
		start = max(len(lines)-excerptLines, 0)
	}

	return strings.Join(lines[start:min(start+excerptLines, len(lines))], "\n")
}
