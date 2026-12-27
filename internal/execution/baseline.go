package execution

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/schemata"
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
	clear(e.reads)
	e.deadlines.Clear()
}

// MarkPassed records that the tests of dir pass on the original code, so that
// CheckPackages does not run them.
func (e *Engine) MarkPassed(dir string) {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	if _, known := e.checked[dir]; !known {
		e.checked[dir] = nil
	}
}

// Reads returns what the tests of the package in dir read in the run in which
// they passed here without any mutation, and false if there is no record of
// such a run.
func (e *Engine) Reads(dir string) (analysis.TestReads, bool) {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	reads, ok := e.reads[filepath.Clean(dir)]

	return reads, ok
}

// goCaches returns the build and module caches of the go command on PATH.
// What they hold follows from inputs that are hashed, and another machine has
// other parts of it.
var goCaches = sync.OnceValue(func() []string {
	out, err := exec.Command("go", "env", "GOCACHE", "GOMODCACHE").Output()
	if err != nil {
		return nil
	}

	return strings.Split(strings.TrimSpace(string(out)), "\n")
})

// noteReads keeps for Reads what a passing run of the tests of the package in
// dir, begun at start, logged to the file log. It looks at what was read right
// away: what later runs, mutants among them, write there is then a change.
func (e *Engine) noteReads(dir, log string, start time.Time) {
	root := analysis.FindModuleRoot(dir)
	// What gomu sets for the tests, and what it writes itself.
	env := []string{"TMPDIR", "TMP", "TEMP", "GOTMPDIR", "PWD", schemata.EnvVar, schemata.EnvRecord, memoryEnv, cpuEnv}

	own := append(e.temp.dirs(), filepath.Join(root, results.Dir))
	own = append(own, goCaches()...)

	reads, err := analysis.ReadTestLog(log, root, dir, start, env, own)
	if err != nil {
		if e.note != nil {
			e.warnMu.Lock()
			defer e.warnMu.Unlock()

			fmt.Fprintf(e.note, "Note: the tests of %s run again next time: %v\n", dir, err)
		}

		return
	}

	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	e.reads[dir] = reads
}

// noTestFiles is what "go test" says of a package without a test file.
const noTestFiles = "[no test files]"

// noteNoTests keeps for Reads that the package in dir, which has no test file,
// read nothing. It can still fail by not building, which its inputs cover.
func (e *Engine) noteNoTests(dir string) {
	reads, err := analysis.NoReads(analysis.FindModuleRoot(dir))
	if err != nil {
		return
	}

	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	e.reads[dir] = reads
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
// pass on the original code. A package whose baseline a run has seen, or that
// MarkPassed was told of, is not run again. The others run with "go test".
//
// timeout is the limit of each run in seconds. Failures are read with Failure
// and Failures, and what passing tests read with Reads.
func (e *Engine) CheckPackages(ctx context.Context, dirs []string, workers, timeout int) error {
	sched := newScheduler()

	for i, dir := range dirs {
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

			// The log flag, which "go test" does not know, also keeps it
			// from answering with an earlier result, which would write none.
			log := filepath.Join(e.overlay.goTmpDir(), testLogName+strconv.Itoa(i))

			defer func() { _ = os.Remove(log) }()

			args := append([]string{"test", "-vet=off", "-failfast"}, e.testArgs...)
			start := time.Now()
			base := e.goTest(ctx, dir, append(args, ".", "-test.testlogfile="+log), time.Duration(timeout)*time.Second)

			switch {
			case ctx.Err() != nil:
			case base.Status == mutation.StatusSurvived, base.Error == errNoTestRan:
				// Flags that select no test of a package leave it untested,
				// which its mutants say, but nothing in it fails.
				// Without a test file no binary ran, which would write the log.
				if _, err := os.Stat(log); err != nil && strings.Contains(base.Output, noTestFiles) {
					e.noteNoTests(dir)
				} else {
					e.noteReads(dir, log, start)
				}

				e.MarkPassed(dir)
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
