//go:build unix

package execution

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

// spinFixture turns into an endless loop when "i + 1" is mutated to "i - 1".
const spinFixture = `package main

func Count(n int) int {
	i := 0
	for i < n {
		i = i + 1
	}

	return i
}

func main() {}
`

// spinTestFixture records the pid of the test binary in $GOMU_TEST_PIDFILE so
// the outer test can check that the process is gone afterwards.
const spinTestFixture = `package main

import (
	"os"
	"strconv"
	"testing"
)

func TestCount(t *testing.T) {
	if f := os.Getenv("GOMU_TEST_PIDFILE"); f != "" {
		if err := os.WriteFile(f, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if got := Count(1); got != 1 {
		t.Fatalf("Count(1) = %d, want 1", got)
	}
}
`

func spinMutant(dir string) mutation.Mutant {
	return mutation.Mutant{
		ID:       "spin",
		Type:     "arithmetic_binary",
		FilePath: filepath.Join(dir, "spin.go"),
		Line:     6,
		Column:   7,
		Original: "+",
		Mutated:  "-",
	}
}

// spinProject writes the spin module and points the fixture test at a pid file.
func spinProject(t *testing.T) (dir, pidFile string) {
	t.Helper()

	dir = newTestModule(t, map[string]string{
		"spin.go":      spinFixture,
		"spin_test.go": spinTestFixture,
	})

	pidFile = filepath.Join(t.TempDir(), "test.pid")
	t.Setenv("GOMU_TEST_PIDFILE", pidFile)

	return dir, pidFile
}

func processAlive(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// readPID returns the pid recorded by the fixture test, failing if the test
// binary never started.
func readPID(t *testing.T, pidFile string) int {
	t.Helper()

	var pid int

	ok := waitFor(time.Second, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil || len(b) == 0 {
			return false
		}

		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))

		return err == nil
	})
	if !ok {
		t.Fatal("test binary never recorded its pid; it did not start before the timeout")
	}

	// Never leave a runaway test binary behind if the assertion below fails.
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	return pid
}

func TestRunSingleMutation_TimeoutKillsTestBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir, pidFile := spinProject(t)

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	defer engine.Close()

	result := engine.runSingleMutation(t.Context(), spinMutant(dir), 10)

	if result.Status != mutation.StatusTimedOut {
		t.Fatalf("expected status %v, got %v\nError: %s\nOutput: %s",
			mutation.StatusTimedOut, result.Status, result.Error, result.Output)
	}

	pid := readPID(t, pidFile)

	if !waitFor(5*time.Second, func() bool { return !processAlive(pid) }) {
		t.Errorf("test binary (pid %d) is still running after the mutant timed out", pid)
	}

	// The go command was killed mid-run, so its $WORK must not outlive the mutant.
	entries, err := os.ReadDir(engine.overlay.baseDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}

	if len(entries) != 0 {
		t.Errorf("overlay dir should be empty after the mutant finished, got %d entries", len(entries))
	}
}

func TestRunMutationsWithContext_CancelKillsTestBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir, pidFile := spinProject(t)

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	defer engine.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	type outcome struct {
		results []mutation.Result
		err     error
	}

	done := make(chan outcome, 1)

	go func() {
		// A long timeout proves it is the cancellation, not the timeout, that stops it.
		res, err := engine.RunMutationsWithContext(ctx, []mutation.Mutant{spinMutant(dir)}, 1, 600)
		done <- outcome{res, err}
	}()

	var pid int

	if !waitFor(60*time.Second, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil || len(b) == 0 {
			return false
		}

		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))

		return err == nil
	}) {
		t.Fatal("test binary never started")
	}

	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	cancel()

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("unexpected error: %v", got.err)
		}

		if len(got.results) != 1 || got.results[0].Status != mutation.StatusError {
			t.Errorf("canceled mutant should be reported as %v, got %+v", mutation.StatusError, got.results)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("RunMutationsWithContext did not return after cancellation")
	}

	if !waitFor(5*time.Second, func() bool { return !processAlive(pid) }) {
		t.Errorf("test binary (pid %d) is still running after cancellation", pid)
	}
}

func TestRunMutationsWithContext_AlreadyCanceledRunsNothing(t *testing.T) {
	t.Parallel()

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	defer engine.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	results, err := engine.RunMutationsWithContext(ctx, []mutation.Mutant{{ID: "a"}, {ID: "b"}}, 2, 30)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	for _, r := range results {
		if r.Status != mutation.StatusError || r.Error != errCanceled {
			t.Errorf("mutant %s: got status %v error %q, want %v %q", r.Mutant.ID, r.Status, r.Error, mutation.StatusError, errCanceled)
		}
	}
}
