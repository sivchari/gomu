package execution

import (
	"bytes"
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

// unequalTest never gives Less equal operands.
const unequalTest = `package m

import "testing"

func TestLess(t *testing.T) {
	if !Less(1, 2) || Less(3, 2) {
		t.Fatal("Less")
	}
}
`

// TestRunAll_FirstRunsMadeAtOnceRecordOnce checks a package with few mutants
// and workers to make its first runs at once, which records in one of them.
func TestRunAll_FirstRunsMadeAtOnceRecordOnce(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": unequalTest}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	stats := e.Stats()
	if results[0].Status != mutation.StatusSurvived || stats.Overlaid != 0 || stats.Selected != 1 ||
		stats.Phases[PhaseRecord].Processes != 1 || stats.Phases[PhaseMutants].Processes == 0 {
		t.Errorf("status %s, stats %+v; want a survivor that ran, with one build and one recording run",
			results[0].Status, stats)
	}
}

// failsRecorded has a test that passes by itself and fails, while recording,
// after the other ran.
const failsRecorded = `package m

import (
	"os"
	"testing"
)

var ran bool

//go:noinline
func check(t *testing.T, f func()) { t.Run("case", func(t *testing.T) { f() }) }

func TestEqual(t *testing.T) {
	ran = true

	Less(2, 2)
}

func TestLess(t *testing.T) {
	if ran && os.Getenv("GOMU_RECORD") != "" {
		t.Fatal("recorded after TestEqual")
	}

	check(t, func() {
		if !Less(1, 2) || Less(3, 2) {
			t.Fatal("Less")
		}
	})
}
`

// TestRunAll_DoesNotRunAllTestsAgainWhereTheirRecordingFailed checks that a
// recording of all tests that did not pass is not made a second time: tests that
// hang in it would be waited for twice.
func TestRunAll_DoesNotRunAllTestsAgainWhereTheirRecordingFailed(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": failsRecorded}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 2, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	// One run of all tests and one of each.
	if stats := e.Stats(); results[0].Status != mutation.StatusSurvived || stats.Phases[PhaseRecord].Processes != 3 {
		t.Errorf("status %s, recording processes %d; want SURVIVED and 3",
			results[0].Status, stats.Phases[PhaseRecord].Processes)
	}
}

// compareWithEveryTest runs every mutant of a.go in files with test selection
// and without it, which must give each the same status. It returns the engine
// of the run with it, what that run warned and the results of the run without.
func compareWithEveryTest(t *testing.T, files map[string]string) (*Engine, string, []mutation.Result) {
	t.Helper()

	bc, mutants := module(t, files, "a.go")

	var warnings bytes.Buffer

	run := func(selecting bool) (*Engine, []mutation.Result) {
		e := engineFor(t, bc, ModeSchemata)
		e.SetTestSelection(selecting)

		if selecting {
			e.SetWarnWriter(&warnings)
		}

		results, err := e.RunAll(context.Background(), mutants, 2, 60, nil)
		if err != nil {
			t.Fatal(err)
		}

		return e, results
	}

	selected, with := run(true)
	_, without := run(false)

	for i, m := range mutants {
		if with[i].Status != without[i].Status {
			t.Errorf("line %d, %s: %s with test selection, %s running every test\n%s",
				m.Line, m.Description, with[i].Status, without[i].Status, without[i].Output)
		}
	}

	return selected, warnings.String(), without
}

// countSrc counts what one test leaves for the next: Accept(0) counted by
// mistake is only seen by the test that reads the count, in which x < 0 and
// x <= 0 agree.
const countSrc = `package m

var dropped int

func Accept(x int) {
	if x < 0 {
		dropped++
	}
}

func Dropped() int { return dropped }
`

const countTest = `package m

import "testing"

func TestZero(t *testing.T) { Accept(0) }

func TestOneNegative(t *testing.T) {
	Accept(-1)

	if got := Dropped(); got != 1 {
		t.Fatalf("Dropped() = %d, want 1", got)
	}
}
`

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

// TestRunAll_AgreesWithRunningEveryTest checks packages in which leaving out a
// test would change a verdict, or rewriting them would keep the mutants from
// being switched.
func TestRunAll_AgreesWithRunningEveryTest(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
	}{
		{"state shared between tests", map[string]string{"a.go": countSrc, "a_test.go": countTest}},
		{"names of function literals", map[string]string{"a.go": namesSrc, "a_test.go": namesTest}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			e, warnings, _ := compareWithEveryTest(t, c.files)

			if stats := e.Stats(); stats.Overlaid != 0 || stats.Selected != 1 || warnings != "" {
				t.Errorf("%d built on their own, %d selected, warnings %q; want one build and no warning",
					stats.Overlaid, stats.Selected, warnings)
			}
		})
	}
}
