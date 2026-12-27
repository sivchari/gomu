package execution

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

const valuesSrc = `package m

func Less(a, b int) bool { return a < b }
`

// valuesTest is a test file whose tests write their names to the file log each
// time they run. TestEqual, if wanted, is the one test in which a <= b differs
// from a < b, and it does not notice.
func valuesTest(log string, equal bool) string {
	src := `package m

import (
	"os"
	"testing"
)

func note(name string) {
	f, err := os.OpenFile(` + strconv.Quote(log) + `, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()

	_, _ = f.WriteString(name + "\n")
}

func TestLess(t *testing.T) {
	note("TestLess")

	if !Less(1, 2) || Less(3, 2) {
		t.Fatal("Less")
	}
}
`
	if equal {
		src += `
func TestEqual(t *testing.T) {
	note("TestEqual")
	Less(2, 2)
}
`
	}

	return src
}

// runsOf returns how often the test name wrote to log.
func runsOf(t *testing.T, log, name string) int {
	t.Helper()

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}

	return strings.Count(string(data), name+"\n")
}

// runLessOrEqual runs the mutant of valuesSrc that changes < into <=. setUp is
// given the ID of the mutant.
func runLessOrEqual(t *testing.T, equal bool, setUp func(*Engine, string), args ...string) (mutation.Result, *Engine, string) {
	t.Helper()

	log := filepath.Join(t.TempDir(), "runs")

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": valuesTest(log, equal)}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	e := engineFor(t, bc, ModeSchemata, args...)
	setUp(e, mutants[i].ID)

	var warnings bytes.Buffer

	e.SetWarnWriter(&warnings)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 2, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if warnings.Len() > 0 {
		t.Logf("warnings: %s", warnings.String())
	}

	return results[0], e, log
}

func asItIs(*Engine, string) {}

// TestValues_RunsEveryTestOnceAValueDiffersInOne checks that the tests that see
// no other value run against the mutant with the one that does: what a test
// leaves behind is what another may fail on.
func TestValues_RunsEveryTestOnceAValueDiffersInOne(t *testing.T) {
	t.Parallel()

	got, e, log := runLessOrEqual(t, true, asItIs)

	if got.Status != mutation.StatusSurvived || !sameSet(got.CoveredBy, []string{"TestLess", "TestEqual"}) {
		t.Errorf("status %s covered by %v, want SURVIVED covered by both tests", got.Status, got.CoveredBy)
	}

	if less, equal := runsOf(t, log, "TestLess"), runsOf(t, log, "TestEqual"); equal != less {
		t.Errorf("TestLess ran %d times and TestEqual %d, want the mutant to run both", less, equal)
	}

	if stats := e.Stats(); stats.Unchanged != 0 || stats.Phases[PhaseMutants].Processes == 0 {
		t.Errorf("unchanged %d, mutant processes %d, want a run", stats.Unchanged, stats.Phases[PhaseMutants].Processes)
	}
}

// TestValues_SurvivesWithoutARunWhatNeverDiffers checks a mutant whose
// expression has the original's value at every evaluation: it is reported as a
// survivor of the tests that reach it, no process runs for it, and the overlay
// engine, which builds it on its own, agrees.
func TestValues_SurvivesWithoutARunWhatNeverDiffers(t *testing.T) {
	t.Parallel()

	got, e, _ := runLessOrEqual(t, false, func(e *Engine, _ string) { e.SetVerify(1) })

	if got.Status != mutation.StatusSurvived || !sameSet(got.CoveredBy, []string{"TestLess"}) {
		t.Errorf("status %s covered by %v, want SURVIVED covered by TestLess", got.Status, got.CoveredBy)
	}

	stats := e.Stats()
	if stats.Unchanged != 1 || stats.Phases[PhaseMutants].Processes != 0 {
		t.Errorf("unchanged %d, mutant processes %d, want 1 and none", stats.Unchanged, stats.Phases[PhaseMutants].Processes)
	}

	if stats.Verified != 1 || stats.Mismatches != 0 {
		t.Errorf("verified %d with %d mismatches, want the overlay to agree", stats.Verified, stats.Mismatches)
	}
}

// TestValues_RunsWhatAnEarlierRunSawKilled checks that a mutant with a test
// that killed it before runs, although the record says nothing differs.
func TestValues_RunsWhatAnEarlierRunSawKilled(t *testing.T) {
	t.Parallel()

	_, e, _ := runLessOrEqual(t, false, func(e *Engine, id string) {
		e.SetPriorKillers(map[string]string{id: "TestLess"})
	})

	if stats := e.Stats(); stats.Unchanged != 0 || stats.Phases[PhaseMutants].Processes == 0 {
		t.Errorf("unchanged %d, mutant processes %d, want a run", stats.Unchanged, stats.Phases[PhaseMutants].Processes)
	}
}

// TestValues_ComparesNothingWhereARunNeedNotRepeat checks the settings under
// which every test that reaches a mutant runs against it.
func TestValues_ComparesNothingWhereARunNeedNotRepeat(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		setUp func(*Engine, string)
		args  []string
	}{
		{"shuffle", asItIs, []string{"-shuffle=on"}},
		{"race", asItIs, []string{"-race"}},
		{"no selection", func(e *Engine, _ string) { e.SetTestSelection(false) }, nil},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got, e, _ := runLessOrEqual(t, false, c.setUp, c.args...)

			if stats := e.Stats(); got.Status != mutation.StatusSurvived || stats.Unchanged != 0 || stats.Phases[PhaseMutants].Processes == 0 {
				t.Errorf("status %s, unchanged %d, mutant processes %d; want a survivor that ran",
					got.Status, stats.Unchanged, stats.Phases[PhaseMutants].Processes)
			}
		})
	}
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

// wildSrc has an operand that only a check keeps from faulting, in a way no
// recover stops.
const wildSrc = `package m

func Positive(ok bool, p *int) bool { return ok && *p > 0 }
`

const wildPointer = `package m

import "unsafe"

var address = uintptr(1) << 46

func Wild() *int { return (*int)(unsafe.Pointer(address)) }
`

const wildTest = `package m

import "testing"

func TestPositive(t *testing.T) {
	one := 1
	if Positive(false, Wild()) || !Positive(true, &one) {
		t.Fatal("Positive")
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

// racySrc and racyTest have no race: the goroutine writes what Ready only reads
// for its owner, which asks after the goroutine is done. A comparison, or a
// mutant, that reads it for another races. The goroutine writes the value that
// is already there, so that what such a mutant returns does not depend on when
// it reads: only the race detector tells it from the original.
const racySrc = `package m

var shared = 1

func Ready(owner bool) bool { return owner && shared > 0 }
`

const racyTest = `package m

import "testing"

func TestReady(t *testing.T) {
	done := make(chan struct{})

	go func() {
		defer close(done)

		for range 100 {
			shared = 1
		}
	}()

	if Ready(false) {
		t.Fatal("ready")
	}

	<-done

	if !Ready(true) {
		t.Fatal("not ready")
	}
}
`

// TestValues_WhereTheFirstRunsAreMadeAtOnce checks a package with few mutants
// and workers to make its first runs at once, which records in one of them.
func TestValues_WhereTheFirstRunsAreMadeAtOnce(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
		// records is one recording run for each build.
		unchanged, records int
	}{
		{"a value that never differs", map[string]string{"a.go": valuesSrc, "a_test.go": valuesTest(os.DevNull, false)}, 1, 1},
		{"names of function literals", map[string]string{"a.go": namesSrc, "a_test.go": namesTest}, 0, 2},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			bc, mutants := module(t, c.files, "a.go")

			if c.unchanged > 0 {
				i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")
				mutants = mutants[i : i+1]
			}

			e := engineFor(t, bc, ModeSchemata)

			if _, err := e.RunAll(context.Background(), mutants, 4, 60, nil); err != nil {
				t.Fatal(err)
			}

			stats := e.Stats()
			if stats.Unchanged < c.unchanged || stats.Overlaid != 0 || stats.Selected != 1 || stats.Phases[PhaseRecord].Processes != c.records {
				t.Errorf("%d unchanged, %d built on their own, %d selected, %d recording runs; want %d, 0, 1 and %d",
					stats.Unchanged, stats.Overlaid, stats.Selected, stats.Phases[PhaseRecord].Processes, c.unchanged, c.records)
			}
		})
	}
}

// compareWithEveryTest runs every mutant of a.go in files with test selection
// and without it, which must give each the same status, and returns the engine
// of the run with it and what that run warned.
func compareWithEveryTest(t *testing.T, files map[string]string) (*Engine, string) {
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

	return selected, warnings.String()
}

// TestValues_AgreesWithRunningEveryTest checks packages in which leaving out a
// test, or evaluating what the program skips, would change a verdict or keep the
// mutants from being switched.
func TestValues_AgreesWithRunningEveryTest(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
	}{
		{"state shared between tests", map[string]string{"a.go": countSrc, "a_test.go": countTest}},
		{"a pointer made with unsafe", map[string]string{"a.go": wildSrc, "wild.go": wildPointer, "a_test.go": wildTest}},
		{"names of function literals", map[string]string{"a.go": namesSrc, "a_test.go": namesTest}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			e, warnings := compareWithEveryTest(t, c.files)

			if stats := e.Stats(); stats.Overlaid != 0 || stats.Selected != 1 || warnings != "" {
				t.Errorf("%d built on their own, %d selected, warnings %q; want one build and no warning",
					stats.Overlaid, stats.Selected, warnings)
			}
		})
	}
}

// TestValues_ComparesNothingForFlagsFromGOFLAGS checks the flags that reach the
// build and the runs through the go command's own settings.
func TestValues_ComparesNothingForFlagsFromGOFLAGS(t *testing.T) {
	for _, flag := range []string{"-race", "-shuffle=on"} {
		t.Run(flag, func(t *testing.T) {
			t.Setenv("GOFLAGS", os.Getenv("GOFLAGS")+" "+flag)

			e, warnings := compareWithEveryTest(t, map[string]string{"a.go": racySrc, "a_test.go": racyTest})

			if stats := e.Stats(); stats.Unchanged != 0 || stats.Overlaid != 0 || warnings != "" {
				t.Errorf("%d unchanged, %d built on their own, warnings %q; want every mutant run in one build",
					stats.Unchanged, stats.Overlaid, warnings)
			}
		})
	}
}

// valuesHelper makes the stack of its subtest name no test, so that the tests
// are recorded one by one. TestEqual is the one test in which a <= b differs.
const valuesHelper = `package m

import "testing"

//go:noinline
func check(t *testing.T, f func()) { t.Run("case", func(t *testing.T) { f() }) }

func TestLess(t *testing.T) {
	check(t, func() {
		if !Less(1, 2) || Less(3, 2) {
			t.Fatal("Less")
		}
	})
}

func TestEqual(t *testing.T) {
	if Less(2, 2) != Less(2, 2) {
		t.Fatal("Less")
	}
}
`

// TestValues_OneByOne_DecidesByOneRunOfAllTests checks that values are compared
// where the tests are recorded one by one, and that the overlay engine agrees
// with what was decided without a run. Only TestEqual sees a <= b differ from
// a < b.
func TestValues_OneByOne_DecidesByOneRunOfAllTests(t *testing.T) {
	t.Parallel()

	withoutEqual, _, _ := strings.Cut(valuesHelper, "func TestEqual")

	cases := []struct {
		name      string
		tests     string
		covered   []string
		unchanged int
	}{
		{"a test sees another value", valuesHelper, []string{"TestLess", "TestEqual"}, 0},
		{"no test sees another value", withoutEqual, []string{"TestLess"}, 1},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": c.tests}, "a.go")
			i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

			e := engineFor(t, bc, ModeSchemata)
			e.SetVerify(1)

			results, err := e.RunAll(context.Background(), mutants[i:i+1], 2, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			if got := results[0]; got.Status != mutation.StatusSurvived || !sameSet(got.CoveredBy, c.covered) {
				t.Errorf("status %s covered by %v, want SURVIVED covered by %v", got.Status, got.CoveredBy, c.covered)
			}

			stats := e.Stats()
			if stats.RecordedEach != 1 || stats.Unchanged != c.unchanged || stats.Verified != 1 || stats.Mismatches != 0 {
				t.Errorf("stats %+v, want tests recorded one by one and %d unchanged", stats, c.unchanged)
			}
		})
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

// TestValues_DoesNotRunAllTestsAgainWhereTheirRecordingFailed checks that a
// recording of all tests that did not pass is not made a second time: tests that
// hang in it would be waited for twice.
func TestValues_DoesNotRunAllTestsAgainWhereTheirRecordingFailed(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": failsRecorded}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 2, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	// One run of all tests and one of each.
	if stats := e.Stats(); results[0].Status != mutation.StatusSurvived || stats.Unchanged != 0 || stats.Phases[PhaseRecord].Processes != 3 {
		t.Errorf("status %s, unchanged %d, recording processes %d; want SURVIVED, none and 3",
			results[0].Status, stats.Unchanged, stats.Phases[PhaseRecord].Processes)
	}
}
