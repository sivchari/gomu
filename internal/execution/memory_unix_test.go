//go:build unix

package execution

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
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

// appendTest takes seconds, so that a mutant is given ten times as many: it is
// the memory bound that has to stop one, also on a machine that is slow to hand
// out memory.
const appendTest = `package m

import (
	"testing"
	"time"
)

func TestFill(t *testing.T) {
	if len(Fill(3)) != 3 {
		t.Fatal("Fill")
	}

	time.Sleep(3 * time.Second)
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
	// A pause before the allocation must not disable the bound.
	quiet := strings.Replace(appendTest, "\tif len", "\ttime.Sleep(time.Second)\n\n\tif len", 1)

	tests := []struct {
		name, test string
		mode       Mode
	}{
		{"schemata", appendTest, ModeSchemata},
		{"overlay", appendTest, ModeOverlay},
		{"schemata after a quiet second", quiet, ModeSchemata},
		{"overlay after a quiet second", quiet, ModeOverlay},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bc, mutants := module(t, map[string]string{"a.go": appendSrc, "a_test.go": tt.test}, "a.go")

			i := mutantAt(t, mutants, appendSrc, "func step", "/", "%")

			e := engineFor(t, bc, tt.mode)

			results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 120, nil)
			if err != nil {
				t.Fatal(err)
			}

			got := results[0]
			if got.Status != mutation.StatusTimedOut || got.Error != ErrorMemoryLimit || got.KilledBy != "" {
				t.Errorf("status %s (%s, killed by %q), want TIMED_OUT from the memory bound\n%s", got.Status, got.Error, got.KilledBy, got.Output)
			}

			if got.Engine != string(tt.mode) {
				t.Errorf("engine = %s, want %s", got.Engine, tt.mode)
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

	// Long enough for the memory to be looked at, and for a mutant to be given
	// ten times as long rather than the two seconds that are the least.
	time.Sleep(time.Second)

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

// timeoutTest waits with a child running when Add is mutated.
const timeoutTest = `package m

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if _, ok := t.Deadline(); !ok {
		t.Fatal("no deadline")
	}

	// The second makes the limit of the mutant ten, and not the two that are the
	// least, within which a busy machine may not get to what follows.
	if Add(5, 3) == 8 {
		time.Sleep(time.Second)

		return
	}

	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}

	dir := %q
	_ = os.WriteFile(dir+"/test.pid", []byte(strconv.Itoa(os.Getpid())), 0o600)
	_ = os.WriteFile(dir+"/child.pid", []byte(strconv.Itoa(child.Process.Pid)), 0o600)

	var never chan struct{}
	<-never
}
`

func TestRunAll_TimeoutStopsTheTestAndItsChild(t *testing.T) {
	t.Parallel()

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			test := fmt.Sprintf(timeoutTest, dir)
			bc, mutants := module(t, map[string]string{"a.go": hangSrc, "a_test.go": test}, "a.go")
			i := mutantAt(t, mutants, hangSrc, "func Add", "+", "-")

			results, err := engineFor(t, bc, mode).RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			got := results[0]
			if got.Status != mutation.StatusTimedOut || got.Error != errTimedOut || got.Engine != string(mode) {
				t.Errorf("status %s (%s) via %s, want TIMED_OUT (%s) via %s", got.Status, got.Error, got.Engine, errTimedOut, mode)
			}

			for _, name := range []string{"test.pid", "child.pid"} {
				pid := readPid(filepath.Join(dir, name))
				if pid == 0 {
					t.Fatalf("%s was not written", name)
				}

				waitFor(t, name+" to die", func() bool { return gone(pid) })
			}
		})
	}
}

func TestRunAll_TimeoutWhenTestReplacesStderr(t *testing.T) {
	t.Parallel()

	const test = `package m

import (
	"os"
	"runtime"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(5, 3) == 8 {
		return
	}

	file, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	os.Stderr = file

	// The original stderr file can be finalized once the variable is replaced.
	runtime.GC()
	runtime.GC()
	select {}
}
`

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()

			bc, mutants := module(t, map[string]string{"a.go": hangSrc, "a_test.go": test}, "a.go")
			i := mutantAt(t, mutants, hangSrc, "func Add", "+", "-")

			results, err := engineFor(t, bc, mode).RunAll(context.Background(), mutants[i:i+1], 1, 30, nil)
			if err != nil {
				t.Fatal(err)
			}

			if got := results[0]; got.Status != mutation.StatusTimedOut || got.Error != errTimedOut || got.Engine != string(mode) {
				t.Errorf("status %s (%s) via %s, want TIMED_OUT (%s) via %s\n%s", got.Status, got.Error, got.Engine, errTimedOut, mode, got.Output)
			}
		})
	}
}
