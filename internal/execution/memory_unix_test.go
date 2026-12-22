//go:build unix

package execution

import (
	"context"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// appendSrc has a loop that appends for ever when step returns 0. A run that
// is not stopped ends at 4GiB, so that a broken bound does not take the memory
// of the machine that runs the test.
const appendSrc = `package m

func step() int { return 3 / 3 }

func Fill(n int) [][]byte {
	var blocks [][]byte

	for i := 0; i < n; i += step() {
		if len(blocks) > 4096 {
			panic("not stopped")
		}

		block := make([]byte, 1<<20)
		for j := 0; j < len(block); j += 4096 {
			block[j] = 1
		}

		blocks = append(blocks, block)
	}

	return blocks
}
`

const appendTest = `package m

import "testing"

func TestFill(t *testing.T) {
	if len(Fill(3)) != 3 {
		t.Fatal("Fill")
	}
}
`

// largestChild returns the largest resident set, in bytes, of the processes
// this one has waited for, and of theirs.
func largestChild(t *testing.T) int64 {
	t.Helper()

	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &ru); err != nil {
		t.Fatal(err)
	}

	peak := int64(ru.Maxrss) //nolint:unconvert // Maxrss is an int32 on 32-bit systems.
	if runtime.GOOS == "darwin" {
		return peak
	}

	return peak * 1024
}

func TestRunAll_StopsAMutantThatAppendsForEver(t *testing.T) {
	tests := []struct {
		name  string
		mode  Mode
		fixed bool
	}{
		{"schemata", ModeSchemata, false},
		{"overlay", ModeOverlay, false},
		// A timeout the user chose does not lift the bound on memory.
		{"fixed timeout", ModeSchemata, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bc, mutants := module(t, map[string]string{"a.go": appendSrc, "a_test.go": appendTest}, "a.go")

			i := mutantAt(t, mutants, appendSrc, "func step", "/", "%")

			e := engineFor(t, bc, tt.mode)
			e.SetFixedTimeout(tt.fixed)

			results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 120, nil)
			if err != nil {
				t.Fatal(err)
			}

			got := results[0]
			if got.Status != mutation.StatusTimedOut || got.Error != ErrorMemoryLimit || got.KilledBy != "" {
				t.Errorf("status %s (%s, killed by %q), want TIMED_OUT from the memory bound\n%s", got.Status, got.Error, got.KilledBy, got.Output)
			}

			if rss := largestChild(t); rss > 5<<29 {
				t.Errorf("a process grew to %d MiB, want under 2560", rss>>20)
			} else {
				t.Logf("largest process: %d MiB", rss>>20)
			}
		})
	}
}

// hugeTest holds more than the least a mutant is given, without touching it,
// and only checks what "+" to "-" or "*" does not change.
const hugeTest = `package m

import (
	"runtime"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	block := make([]byte, 1200<<20)

	time.Sleep(100 * time.Millisecond)

	if Add(0, 0) != 0 {
		t.Fatal("Add")
	}

	runtime.KeepAlive(block)
}
`

func TestRunAll_APackageThatHoldsMuchMemoryKeepsItsVerdicts(t *testing.T) {
	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			bc, mutants := module(t, map[string]string{"a.go": hangSrc, "a_test.go": hugeTest}, "a.go")

			i := mutantAt(t, mutants, hangSrc, "func Add", "+", "-")

			e := engineFor(t, bc, mode)

			results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 120, nil)
			if err != nil {
				t.Fatal(err)
			}

			if got := results[0]; got.Status != mutation.StatusSurvived {
				t.Errorf("status %s (%s), want SURVIVED", got.Status, got.Error)
			}

			if got := e.memoryBound(filepath.Dir(mutants[i].FilePath)); got != 16<<30 {
				t.Errorf("bound = %d MiB, want 16 GiB", got>>20)
			}
		})
	}
}

// deadlockTest blocks for ever, with a child running, when Add is mutated.
const deadlockTest = `package m

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(5, 3) == 8 {
		return
	}

	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}

	dir := os.Getenv("GOMU_HANG_DIR")
	_ = os.WriteFile(dir+"/test.pid", []byte(strconv.Itoa(os.Getpid())), 0o600)
	_ = os.WriteFile(dir+"/child.pid", []byte(strconv.Itoa(child.Process.Pid)), 0o600)

	var never chan struct{}
	<-never
}
`

func TestRunAll_ADeadlockEndsAtTheTimeLimit(t *testing.T) {
	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			hangDir := t.TempDir()
			t.Setenv("GOMU_HANG_DIR", hangDir)

			bc, mutants := module(t, map[string]string{"a.go": hangSrc, "a_test.go": deadlockTest}, "a.go")

			i := mutantAt(t, mutants, hangSrc, "func Add", "+", "-")

			results, err := engineFor(t, bc, mode).RunAll(context.Background(), mutants[i:i+1], 1, 20, nil)
			if err != nil {
				t.Fatal(err)
			}

			if got := results[0]; got.Status != mutation.StatusTimedOut || got.Error != errTimedOut {
				t.Errorf("status %s (%s), want TIMED_OUT from the time limit", got.Status, got.Error)
			}

			for _, name := range []string{"test.pid", "child.pid"} {
				pid := readPid(filepath.Join(hangDir, name))
				if pid == 0 {
					t.Fatalf("%s was not written", name)
				}

				waitFor(t, name+" to die", func() bool { return gone(pid) })
			}
		})
	}
}
