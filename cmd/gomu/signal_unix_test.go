//go:build unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// patience bounds the wait for what must happen. It is generous because a busy
// machine may take minutes, and it costs nothing when the thing happens; it
// stays under the --timeout of the run, so that only the signal can end gomu in
// time.
const patience = 5 * time.Minute

// hangFiles is a module whose only mutants make its test start a child and
// then block for ever.
var hangFiles = map[string]string{
	"go.mod": "module hang\n\ngo 1.21\n",
	"add.go": `package hang

func Add(a, b int) int { return a + b }
`,
	"add_test.go": `package hang

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	// The second makes the limit of a mutant ten, and not the two that are the
	// least, within which a busy machine may not get to what follows.
	if Add(5, 3) == 8 {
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

	_ = child.Wait()
}
`,
}

func TestRun_SignalLeavesNoTestProcess(t *testing.T) {
	if testing.Short() {
		t.Skip("builds gomu and runs the Go toolchain")
	}

	bin := filepath.Join(t.TempDir(), "gomu")
	if out, err := buildSelf(bin).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	// A gomu started by a test that ignores SIGHUP would ignore it too.
	hangups := make(chan os.Signal, 1)

	signal.Notify(hangups, syscall.SIGHUP)
	defer signal.Stop(hangups)

	// Both engines receive the same context cancellation for every signal.
	for _, tc := range []struct {
		engine string
		signal syscall.Signal
	}{
		{"schemata", syscall.SIGINT},
		{"overlay", syscall.SIGTERM},
		{"schemata", syscall.SIGHUP},
	} {
		t.Run(tc.engine+"/"+tc.signal.String(), func(t *testing.T) {
			interruptRun(t, bin, tc.engine, tc.signal)
		})
	}
}

// interruptRun sends sig to a gomu whose mutant hangs, and checks that gomu
// ends and leaves no process and no temporary directory behind.
func interruptRun(t *testing.T, bin, engine string, sig syscall.Signal) {
	t.Helper()

	module, hangDir, tmp := t.TempDir(), t.TempDir(), t.TempDir()

	for name, content := range hangFiles {
		if err := os.WriteFile(filepath.Join(module, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// A timeout this long shows that it is the signal that stops the tests.
	cmd := exec.Command(bin, "run", ".", "--incremental=false", "--timeout=600", "--workers=1", "--engine="+engine)
	cmd.Dir = module

	cmd.Env = append(os.Environ(), "GOMU_HANG_DIR="+hangDir, "TMPDIR="+tmp)

	var output strings.Builder

	cmd.Stdout, cmd.Stderr = &output, &output

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)

	go func() { done <- cmd.Wait() }()

	t.Cleanup(func() { _ = cmd.Process.Kill() })

	var pids []int

	poll(t, patience, "the test to hang", func() bool {
		pids = pids[:0]

		for _, name := range []string{"test.pid", "child.pid"} {
			data, err := os.ReadFile(filepath.Join(hangDir, name))
			if err != nil {
				return false
			}

			pid, err := strconv.Atoi(string(data))
			if err != nil {
				return false
			}

			pids = append(pids, pid)
		}

		return true
	})

	t.Cleanup(func() {
		for _, pid := range pids {
			if !gone(pid) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})

	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		if err == nil || !strings.Contains(output.String(), "interrupted") {
			t.Errorf("gomu ended with %v, want an interrupted run:\n%s", err, output.String())
		}
	case <-time.After(patience):
		t.Fatalf("gomu did not end after %v:\n%s", sig, output.String())
	}

	for _, pid := range pids {
		poll(t, patience, "process "+strconv.Itoa(pid)+" to die", func() bool { return gone(pid) })
	}

	if left, _ := filepath.Glob(filepath.Join(tmp, "gomu_*")); len(left) != 0 {
		t.Errorf("temporary directories remain: %v", left)
	}
}

func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

// poll waits until cond holds, or fails the test.
func poll(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(limit); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
