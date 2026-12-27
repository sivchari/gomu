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
	// The watcher stops looking while nothing is allocated, and must start
	// again when something is.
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

// deadlockTest blocks for ever, with a child running, when Add is mutated. It
// is a format whose verbs take what the test does first and the directory that
// gets the pids.
const deadlockTest = `package m

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	%s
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

// TestRunAll_ADeadlockEndsAtOnce checks that a mutant that leaves every
// goroutine asleep is seen for what it is, unless the tests ask for the
// deadline of the run, which takes a timer that hides it.
func TestRunAll_ADeadlockEndsAtOnce(t *testing.T) {
	// Some of the cases wait for the limit, so all of them wait at once.
	t.Parallel()

	tests := []struct {
		name, first, want string
	}{
		{name: "deadlock", want: "Test execution deadlocked"},
		{
			name:  "tests that ask for the deadline",
			first: `if _, ok := t.Deadline(); !ok { t.Fatal("no deadline") }`,
			want:  errTimedOut,
		},
	}

	for _, tt := range tests {
		for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
			t.Run(tt.name+"/"+string(mode), func(t *testing.T) {
				t.Parallel()

				hangDir := t.TempDir()
				test := fmt.Sprintf(deadlockTest, tt.first, hangDir)

				bc, mutants := module(t, map[string]string{"a.go": hangSrc, "a_test.go": test}, "a.go")

				i := mutantAt(t, mutants, hangSrc, "func Add", "+", "-")

				// The limit covers building the tests, where "go test" runs them.
				results, err := engineFor(t, bc, mode).RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
				if err != nil {
					t.Fatal(err)
				}

				got := results[0]
				if got.Status != mutation.StatusTimedOut || got.Error != tt.want {
					t.Errorf("status %s (%s), want TIMED_OUT (%s)\n%s", got.Status, got.Error, tt.want, got.Output)
				}

				// A run of the original that fails in the switched binary
				// falls back to the overlay, which would hide what is wrong.
				if got.Engine != string(mode) {
					t.Errorf("engine = %s, want %s", got.Engine, mode)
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
}

// printingTest says what the runtime says of a deadlock, and fails.
const printingTest = `package m

import (
	"fmt"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(5, 3) != 8 {
		fmt.Println("fatal error: all goroutines are asleep - deadlock!")
		t.Fatal("Add")
	}
}
`

func TestRunAll_ATestThatPrintsTheDeadlockMessageKills(t *testing.T) {
	t.Parallel()

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()

			bc, mutants := module(t, map[string]string{"a.go": hangSrc, "a_test.go": printingTest}, "a.go")

			i := mutantAt(t, mutants, hangSrc, "func Add", "+", "-")

			results, err := engineFor(t, bc, mode).RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			if got := results[0]; got.Status != mutation.StatusKilled {
				t.Errorf("status %s (%s), want KILLED", got.Status, got.Error)
			}
		})
	}
}
