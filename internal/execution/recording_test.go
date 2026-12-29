package execution

import (
	"context"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// valuesSrc has a mutant, < into <=, that only equal operands tell from it.
const valuesSrc = `package m

func Less(a, b int) bool { return a < b }
`

// driftTest passes operands that differ between its runs, as ones from a clock
// or a random source do: only the run that records what the tests reach gets 3,
// with which a < b and a <= b agree.
const driftTest = `package m

import (
	"os"
	"testing"
)

func TestLess(t *testing.T) {
	b := 2
	if os.Getenv("GOMU_RECORD") != "" {
		b = 3
	}

	if Less(2, b) != (2 < b) {
		t.Fatal("Less")
	}
}
`

// TestRunAll_AValueTheRecordingDidNotSeeStillKills checks that a mutant a test
// reaches runs against it whatever values the recording run saw.
func TestRunAll_AValueTheRecordingDidNotSeeStillKills(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": driftTest}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 2, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := results[0]; got.Status != mutation.StatusKilled || got.KilledBy != "TestLess" {
		t.Errorf("%s by %q, want KILLED by TestLess", got.Status, got.KilledBy)
	}
}

func TestRunAll_RecordsUnderConfiguredVerbosity(t *testing.T) {
	t.Parallel()

	const tests = `package m

import "testing"

func TestLess(t *testing.T) {
	if testing.Verbose() {
		return
	}

	if Less(2, 2) {
		t.Fatal("Less(2, 2)")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": tests}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")
	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(t.Context(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := results[0]; got.Status != mutation.StatusKilled || got.KilledBy != "TestLess" {
		t.Errorf("got %s by %q, want KILLED by TestLess", got.Status, got.KilledBy)
	}
}

// unequalTest never gives Less equal operands.
const unequalTest = `package m

import "testing"

func TestLess(t *testing.T) {
	if !Less(1, 2) || Less(3, 2) {
		t.Fatal("Less")
	}
}
`

// TestRunAll_RecordsOnceAndRunsTheMutant checks that a single recording
// suffices and the mutant still runs even when the recorded operands differ.
func TestRunAll_RecordsOnceAndRunsTheMutant(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": unequalTest}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	stats := e.Stats()
	if results[0].Status != mutation.StatusSurvived || stats.Overlaid != 0 ||
		stats.Phases[PhaseRecord].Processes != 1 || stats.Phases[PhaseMutants].Processes != 1 {
		t.Errorf("status %s, stats %+v; want a survivor that ran, with one build and one recording run",
			results[0].Status, stats)
	}
}

// failsRecorded stops the recording before a test that reaches the mutant.
const failsRecorded = `package m

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("GOMU_RECORD") != "" {
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func TestLess(t *testing.T) {
	if Less(2, 2) {
		t.Fatal("Less(2, 2)")
	}
}
`

func TestRunAll_DoesNotUseCoverageFromAFailedRecording(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": failsRecorded}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 2, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if stats := e.Stats(); results[0].Status != mutation.StatusKilled || stats.Phases[PhaseRecord].Processes != 1 {
		t.Errorf("status %s, recording processes %d; want KILLED and one recording",
			results[0].Status, stats.Phases[PhaseRecord].Processes)
	}
}

// namesSrc and namesTest have a test that checks the name of a function literal,
// which a literal written before it would change.
const namesSrc = `package m

//go:noinline
func Handler(limit int) func(int) bool {
	if limit > 10 {
		limit = 10
	}

	return func(x int) bool { return x > limit }
}
`

const namesTest = `package m

import (
	"reflect"
	"runtime"
	"testing"
)

func TestHandlerName(t *testing.T) {
	got := runtime.FuncForPC(reflect.ValueOf(Handler(3)).Pointer()).Name()
	if got != "example.com/m.Handler.func1" {
		t.Fatalf("name = %s", got)
	}
}

func TestHandler(t *testing.T) {
	if !Handler(3)(4) || Handler(3)(3) || !Handler(20)(11) || Handler(10)(10) {
		t.Fatal("wrong")
	}
}
`

func TestRunAll_PreservesNamesOfFunctionLiterals(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": namesSrc, "a_test.go": namesTest}, "a.go")
	i := mutantAt(t, mutants, namesSrc, "if limit > 10", ">", ">=")
	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(t.Context(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := results[0]; got.Status != mutation.StatusSurvived || got.Engine != string(ModeSchemata) {
		t.Errorf("got %s in %s, want SURVIVED in schemata\n%s", got.Status, got.Engine, got.Output)
	}
}
