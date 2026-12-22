//go:build unix

package execution

import (
	"context"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// selfSignalTest ends its own process by a signal when Add is mutated, which
// looks to gomu exactly like a kill from outside. Sub fails in an ordinary way
// after printing what the go command says of a killed process.
const selfSignalTest = `package m

import (
	"fmt"
	"syscall"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		fmt.Println("some output of the test")
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Minute)
	}
}

func TestSub(t *testing.T) {
	if Sub(5, 2) != 3 {
		fmt.Println("signal: killed")
		t.Fatal("Sub")
	}
}
`

func TestRunAll_ProcessKilledFromOutsideIsNoVerdict(t *testing.T) {
	tests := []struct {
		name      string
		mode      Mode
		selecting bool
	}{
		{name: "schemata", mode: ModeSchemata},
		{name: "schemata with selected tests", mode: ModeSchemata, selecting: true},
		{name: "overlay", mode: ModeOverlay},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": selfSignalTest}, "a.go")

			e := engineFor(t, bc, tt.mode)
			e.SetTestSelection(tt.selecting)

			results, err := e.RunAll(context.Background(), mutants, 2, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			seen := make(map[string]bool)

			for _, r := range results {
				if !strings.HasPrefix(r.Mutant.Type, "arithmetic") {
					continue
				}

				seen[r.Mutant.Function] = true

				want := mutation.StatusKilled
				if r.Mutant.Function == "Add" {
					want = mutation.StatusError

					if !strings.Contains(r.Error, "signal: killed") {
						t.Errorf("%s: the error does not name the signal: %q", r.Mutant.Description, r.Error)
					}
				}

				if r.Status != want {
					t.Errorf("%s in %s: %s, want %s (%s)\n%s", r.Mutant.Description, r.Mutant.Function, r.Status, want, r.Error, r.Output)
				}
			}

			if !seen["Add"] || !seen["Sub"] {
				t.Fatalf("no mutant of Add and of Sub in %v", results)
			}
		})
	}
}

func TestReportedSignal(t *testing.T) {
	const tail = "FAIL\texample.com/m\t0.5s\nFAIL\n"

	tests := []struct {
		name, output, want string
	}{
		{"killed with output before", "=== RUN x\nsignal: killed\n" + tail, "killed"},
		{"terminated", "signal: terminated\n" + tail, "terminated"},
		{"without the last line", "signal: hangup\nFAIL\texample.com/m\t0.5s\n", "hangup"},
		{"a crash", "signal: segmentation fault (core dumped)\n" + tail, ""},
		{"printed by a test that failed", "signal: killed\n--- FAIL: TestSub (0.00s)\nFAIL\n" + tail, ""},
		{"printed inside a line", "run: signal: killed\n" + tail, ""},
		{"an ordinary failure", "--- FAIL: TestSub (0.00s)\nFAIL\n" + tail, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reportedSignal(tt.output); got != tt.want {
				t.Errorf("reportedSignal(%q) = %q, want %q", tt.output, got, tt.want)
			}
		})
	}
}
