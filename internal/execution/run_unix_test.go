//go:build unix

package execution

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

const hangSrc = `package m

func Add(a, b int) int { return a + b }
`

const hangTest = `package m

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestHang records its pid and that of a child it started, then waits.
func TestHang(t *testing.T) {
	// The mutant is only run against a test that reaches it.
	_ = Add(1, 2)

	// The baseline run, with no mutant on, must pass.
	// It takes a second, so that a mutant is given ten, and not the two that are
	// the least, within which a busy machine may not get to what follows.
	if v := os.Getenv("GOMU_ACTIVE"); v == "" || strings.HasSuffix(v, ":0") {
		time.Sleep(time.Second)

		return
	}

	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}

	dir := os.Getenv("GOMU_HANG_DIR")
	_ = os.WriteFile(dir+"/test.pid", []byte(strconv.Itoa(os.Getpid())), 0o600)
	_ = os.WriteFile(dir+"/child.pid", []byte(strconv.Itoa(child.Process.Pid)), 0o600)

	time.Sleep(time.Hour)
}
`

// hangEngine returns an engine and the directory in which the hanging test
// reports its pids.
func hangEngine(t *testing.T) (*Engine, []mutation.Mutant, string) {
	t.Helper()

	hangDir := t.TempDir()
	t.Setenv("GOMU_HANG_DIR", hangDir)

	bc, mutants := module(t, map[string]string{"a.go": hangSrc, "a_test.go": hangTest}, "a.go")

	// -timeout stops the test binary from giving up by itself: it is gomu that
	// has to end it.
	e := engineFor(t, bc, ModeSchemata, "-timeout", "1h")

	old := timeoutGrace
	timeoutGrace = 100 * time.Millisecond

	t.Cleanup(func() { timeoutGrace = old })

	for _, m := range mutants {
		if m.Type == "arithmetic_binary" {
			return e, []mutation.Mutant{m}, hangDir
		}
	}

	t.Fatal("no arithmetic mutant")

	return nil, nil, ""
}

func TestRunAll_TimeoutLeavesNoProcess(t *testing.T) {
	e, mutants, hangDir := hangEngine(t)

	results, err := e.RunAll(context.Background(), mutants, 1, 10, nil)
	if err != nil {
		t.Fatal(err)
	}

	if results[0].Status != mutation.StatusTimedOut {
		t.Errorf("status = %s, want TIMED_OUT (%s)", results[0].Status, results[0].Error)
	}

	for _, name := range []string{"test.pid", "child.pid"} {
		pid := readPid(filepath.Join(hangDir, name))
		if pid == 0 {
			t.Fatalf("%s was not written", name)
		}

		waitFor(t, name+" to die", func() bool { return gone(pid) })
	}
}

func TestRunAll_InterruptKillsTheTestsAndReturns(t *testing.T) {
	e, mutants, hangDir := hangEngine(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var runErr error

	done := make(chan struct{})

	go func() {
		defer close(done)

		_, runErr = e.RunAll(ctx, mutants, 1, 3600, nil)
	}()

	waitFor(t, "the test to start", func() bool {
		select {
		case <-done:
			t.Fatalf("RunAll returned before the test started: %v", runErr)
		default:
		}

		return readPid(filepath.Join(hangDir, "child.pid")) != 0
	})

	cancel()

	select {
	case <-done:
	case <-time.After(patience):
		t.Fatal("RunAll did not return after the interrupt")
	}

	if !errors.Is(runErr, context.Canceled) {
		t.Errorf("error = %v, want one wrapping context.Canceled", runErr)
	}

	for _, name := range []string{"test.pid", "child.pid"} {
		pid := readPid(filepath.Join(hangDir, name))
		waitFor(t, name+" to die", func() bool { return gone(pid) })
	}

	// The staging directory goes with the engine.
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(e.overlay.baseDir); !os.IsNotExist(err) {
		t.Errorf("the temporary directory %s was not removed", e.overlay.baseDir)
	}
}
