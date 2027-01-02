//go:build unix

package execution

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

// script writes an executable shell script that stands in for a test binary.
func script(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "fake.test")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	return path
}

// waitFor polls until cond holds, or fails the test.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(patience)

	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// readPid returns the pid written to path, or 0 while it is not there yet.
func readPid(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}

	return pid
}

// gone reports whether no process has the given pid any more.
func gone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// TestRunTestBinary_Status checks what a run is taken to have done, and what
// that says of the mutant.
func TestRunTestBinary_Status(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		kind   outcomeKind
		status mutation.Status
		output string
	}{
		{"success survives", "echo ok", outcomePassed, mutation.StatusSurvived, "ok"},
		{"timeout", `printf 'panic: test timed out after 30s\n\ngoroutine 5 [running]:\ntesting.(*M).startAlarm.func1()\n'; exit 2`, outcomeTimedOut, mutation.StatusTimedOut, ""},
		{"timeout in passing output", "echo 'panic: test timed out after 30s'", outcomePassed, mutation.StatusSurvived, "timed out"},
		{"timeout in failing output", "echo 'panic: test timed out after 30s'; exit 1", outcomeFailed, mutation.StatusKilled, "timed out"},
		{"failing test kills", "echo FAIL; exit 1", outcomeFailed, mutation.StatusKilled, "FAIL"},
		{"a crash kills", "echo panic: boom; exit 2", outcomeFailed, mutation.StatusKilled, "panic: boom"},
		{"killed from outside", "kill -KILL $$", outcomeInconclusive, mutation.StatusError, ""},
		{"terminated from outside", "kill -TERM $$", outcomeInconclusive, mutation.StatusError, ""},
		{"interrupted from outside", "kill -INT $$", outcomeInconclusive, mutation.StatusError, ""},
		{"hung up from outside", "kill -HUP $$", outcomeInconclusive, mutation.StatusError, ""},
		{"a segmentation fault kills", "kill -SEGV $$", outcomeFailed, mutation.StatusKilled, ""},
		{"an abort kills", "kill -ABRT $$", outcomeFailed, mutation.StatusKilled, ""},
		{"rejected flags are an error", "echo 'flag provided but not defined: -test.x'; exit 2", outcomeInconclusive, mutation.StatusError, "flag provided"},
		{"the active mutant is passed", "echo active=$GOMU_ACTIVE", outcomePassed, mutation.StatusSurvived, "active=nonce:7"},
		{"no test ran is an error", "echo 'testing: warning: no tests to run'", outcomeNoTests, mutation.StatusError, "no tests to run"},
		{"memory", "echo '" + memoryMessage + "'; exit 2", outcomeTimedOut, mutation.StatusTimedOut, ""},
	}
	limits := map[string]string{"memory": ErrorMemoryLimit, "timeout": errTimedOut}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GOMU_ACTIVE", "99") // must be replaced, not inherited

			got := runTestBinary(context.Background(), binaryRun{bin: script(t, tt.body), dir: t.TempDir(), active: "nonce:7", timeout: 30 * time.Second})
			res := got.result()

			if got.kind != tt.kind || res.Status != tt.status {
				t.Errorf("kind %d, status %s; want %d, %s (output %q, error %q)", got.kind, res.Status, tt.kind, tt.status, res.Output, res.Error)
			}

			if !strings.Contains(res.Output, tt.output) {
				t.Errorf("output = %q, want it to contain %q", res.Output, tt.output)
			}

			// A run that timed out says which limit it met.
			if want := limits[tt.name]; res.Error != want && got.kind == outcomeTimedOut {
				t.Errorf("error = %q, want %q", res.Error, want)
			}
		})
	}
}

// TestTestRun_BinaryOfAnotherSystem checks that such a binary runs through the
// program "go test" would run it through.
func TestTestRun_BinaryOfAnotherSystem(t *testing.T) {
	name := "go_plan9_" + runtime.GOARCH + "_exec"
	program := filepath.Join(t.TempDir(), name)

	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // It is looked up as a program.
		t.Fatal(err)
	}

	t.Setenv("PATH", filepath.Dir(program)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOOS", "plan9")
	t.Setenv("GOARCH", runtime.GOARCH)

	for args, want := range map[string]string{"": program, "-exec=env": "env"} {
		e := &Engine{testArgs: strings.Fields(args), warn: os.Stderr}

		if got := e.testRun().Exec; !slices.Equal(got, []string{want}) {
			t.Errorf("%q: the binary runs through %q, want %q", args, got, want)
		}
	}
}

// TestExecute_TestTimeout checks which -test.timeout the runs of a package get.
func TestExecute_TestTimeout(t *testing.T) {
	tests := []struct {
		name     string
		testArgs []string
		want     string
	}{
		{"the run's limit", nil, "-test.timeout=5m0s"},
		{"the user's own", []string{"-timeout=2m"}, "-test.timeout=2m"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, err := New()
			if err != nil {
				t.Fatal(err)
			}

			defer func() { _ = e.Close() }()

			e.SetTestArgs(tt.testArgs)

			res := e.execute(context.Background(), binaryRun{
				bin:     script(t, `echo "$@"`),
				dir:     t.TempDir(),
				args:    e.testRun().Flags,
				timeout: 5 * time.Minute,
			})

			if strings.Count(res.Output, "-test.timeout") != 1 || !strings.Contains(res.Output, tt.want) {
				t.Errorf("arguments = %q, want %q", res.Output, tt.want)
			}
		})
	}
}

func TestExecute_TestTimeoutVerdict(t *testing.T) {
	t.Parallel()

	const tests = `package m

import (
	"fmt"
	"testing"
)

func TestHang(t *testing.T) {
	fmt.Print("working")
	select {}
}

func TestPanic(t *testing.T) {
	panic("test timed out after 100ms")
}

func TestNoDeadline(t *testing.T) {
	if _, ok := t.Deadline(); ok {
		t.Fatal("-timeout=0 should disable the Go deadline")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": tests}, "a.go")
	e := engineFor(t, bc, ModeOverlay)
	dir := filepath.Dir(mutants[0].FilePath)
	ctx := t.Context()
	bin, res := e.buildTests(ctx, dir, "", t.TempDir(), time.Minute)

	if bin == "" {
		t.Fatalf("building fixture tests: %s\n%s", res.Error, res.Output)
	}

	for _, tc := range []struct {
		name, test, limit string
		want              mutation.Status
	}{
		{"explicit timeout", "TestHang", "100ms", mutation.StatusTimedOut},
		{"explicit timeout with ordinary panic", "TestPanic", "100ms", mutation.StatusKilled},
		{"injected timeout with ordinary panic", "TestPanic", "", mutation.StatusKilled},
		{"disabled timeout", "TestNoDeadline", "0", mutation.StatusSurvived},
	} {
		for _, format := range []string{"plain", "json"} {
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				args := []string{"-run=^" + tc.test + "$"}
				if tc.limit != "" {
					args = append(args, "-timeout="+tc.limit)
				}

				if format == "json" {
					args = append(args, "-json")
				}

				e.SetTestArgs(args)

				got := e.execute(ctx, binaryRun{bin: bin, dir: dir, args: e.testRun().Flags, timeout: 2 * time.Second})
				if got.Status != tc.want || tc.want == mutation.StatusTimedOut && got.Error != errTimedOut {
					t.Errorf("status %s (%s), want %s\n%s", got.Status, got.Error, tc.want, got.Output)
				}
			})
		}
	}
}

// TestRunTestBinary_Environment checks what go test gives a test: the package
// directory as PWD, the go tool's directory in front of PATH, and no
// GOMU_ACTIVE unless one is asked for.
func TestRunTestBinary_Environment(t *testing.T) {
	t.Setenv("GOMU_ACTIVE", "outer:3")

	dir := t.TempDir()

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	got := runTestBinary(context.Background(), binaryRun{bin: script(t, `echo "pwd=$PWD"; echo "active=[$GOMU_ACTIVE]"; echo "path=$PATH"`), dir: resolved}).result()

	for _, want := range []string{"pwd=" + resolved, "active=[]"} {
		if !strings.Contains(got.Output, want) {
			t.Errorf("output lacks %q:\n%s", want, got.Output)
		}
	}

	if bin := goBinDir(); bin != "" && !strings.Contains(got.Output, "path="+bin+string(os.PathListSeparator)) {
		t.Errorf("PATH does not start with %s:\n%s", bin, got.Output)
	}
}

func TestRunTestBinary_CannotStart(t *testing.T) {
	got := runTestBinary(context.Background(), binaryRun{bin: filepath.Join(t.TempDir(), "missing"), dir: t.TempDir()}).result()
	if got.Status != mutation.StatusError || got.Error == "" {
		t.Errorf("a binary that cannot start must be an error with a reason, got %s %q", got.Status, got.Error)
	}
}

func TestRunTestBinary_RunsInThePackageDirectory(t *testing.T) {
	dir := t.TempDir()

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	got := runTestBinary(context.Background(), binaryRun{bin: script(t, "pwd -P"), dir: dir}).result()
	if !strings.Contains(got.Output, resolved) {
		t.Errorf("ran in %q, want %q", strings.TrimSpace(got.Output), resolved)
	}
}

func TestRunTestBinary_Flags(t *testing.T) {
	got := runTestBinary(context.Background(), binaryRun{bin: script(t, `echo "$@"`), dir: t.TempDir(), timeout: time.Minute, args: []string{"-test.run=X"}}).result()

	want := []string{"-test.paniconexit0", "-test.run=X", "-test.timeout=1m0s"}
	if !slices.Equal(strings.Fields(got.Output), want) {
		t.Errorf("arguments = %q, want %s", got.Output, want)
	}
}

// TestRunTestBinary_TimeoutKillsTheProcessGroup checks that a test that
// started children leaves nothing running once it times out.
func TestRunTestBinary_TimeoutKillsTheProcessGroup(t *testing.T) {
	old := timeoutGrace
	timeoutGrace = 50 * time.Millisecond

	t.Cleanup(func() { timeoutGrace = old })

	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := script(t, `sleep 300 &
echo $! > "`+pidFile+`"
wait`)

	// A busy machine may take longer than the limit to get the script to its
	// child, so it is tried again with a longer one.
	pid := 0
	for limit := 500 * time.Millisecond; pid == 0 && limit < time.Minute; limit *= 2 {
		start := time.Now()
		got := runTestBinary(context.Background(), binaryRun{bin: bin, dir: t.TempDir(), timeout: limit}).result()

		if got.Status != mutation.StatusTimedOut {
			t.Fatalf("status = %s, want TIMED_OUT (error %q)", got.Status, got.Error)
		}

		// Well short of the 300 seconds the child sleeps.
		if took := time.Since(start); took > limit+2*time.Minute {
			t.Errorf("the timeout of %v took %v", limit, took)
		}

		pid = readPid(pidFile)
	}

	if pid == 0 {
		t.Fatal("the script did not report its child")
	}

	waitFor(t, "the child to die", func() bool { return gone(pid) })
}

func TestRunTestBinary_CancelKillsTheProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := script(t, `sleep 300 &
echo $! > "`+pidFile+`"
wait`)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		for readPid(pidFile) == 0 {
			time.Sleep(10 * time.Millisecond)
		}

		cancel()
	}()

	got := runTestBinary(ctx, binaryRun{bin: bin, dir: t.TempDir(), timeout: time.Minute}).result()
	want := "interrupted"

	if got.Status != mutation.StatusError || got.Error != want {
		t.Errorf("a cancelled run must report %q, got %s %q", want, got.Status, got.Error)
	}

	waitFor(t, "the child to die", func() bool { return gone(readPid(pidFile)) })
}

// TestRunTestBinary_FinishedTestLeavesNoChildren covers a test that exits
// normally while a background process it started is still running.
func TestRunTestBinary_FinishedTestLeavesNoChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := script(t, `sleep 300 >/dev/null 2>&1 &
echo $! > "`+pidFile+`"`)

	got := runTestBinary(context.Background(), binaryRun{bin: bin, dir: t.TempDir(), timeout: time.Minute}).result()
	if got.Status != mutation.StatusSurvived {
		t.Fatalf("status = %s (%q)", got.Status, got.Error)
	}

	pid := readPid(pidFile)
	if pid == 0 {
		t.Fatal("the script did not report its child")
	}

	waitFor(t, "the child to die", func() bool { return gone(pid) })
}
