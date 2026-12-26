package execution

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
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

// runLessOrEqual runs the mutant of valuesSrc that changes < into <=.
func runLessOrEqual(t *testing.T, equal bool, setUp func(*Engine), args ...string) (mutation.Result, *Engine, string) {
	t.Helper()

	log := filepath.Join(t.TempDir(), "runs")

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": valuesTest(log, equal)}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	e := engineFor(t, bc, ModeSchemata, args...)
	setUp(e)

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

// TestValues_RunsOnlyTheTestsThatSeeAnotherValue checks that a test that
// reaches a mutant and computes the original's value every time is not run
// against it, and still covers it.
func TestValues_RunsOnlyTheTestsThatSeeAnotherValue(t *testing.T) {
	t.Parallel()

	got, e, log := runLessOrEqual(t, true, func(*Engine) {})

	if got.Status != mutation.StatusSurvived || !sameSet(got.CoveredBy, []string{"TestLess", "TestEqual"}) {
		t.Errorf("status %s covered by %v, want SURVIVED covered by both tests", got.Status, got.CoveredBy)
	}

	if less, equal := runsOf(t, log, "TestLess"), runsOf(t, log, "TestEqual"); equal != less+1 {
		t.Errorf("TestLess ran %d times and TestEqual %d, want the mutant to run TestEqual alone", less, equal)
	}

	if stats := e.Stats(); stats.Unchanged != 0 {
		t.Errorf("%d mutant(s) decided without a run", stats.Unchanged)
	}
}

// TestValues_SurvivesWithoutARunWhatNeverDiffers checks a mutant whose
// expression has the original's value at every evaluation: it is reported as a
// survivor of the tests that reach it, no process runs for it, and the overlay
// engine, which builds it on its own, agrees.
func TestValues_SurvivesWithoutARunWhatNeverDiffers(t *testing.T) {
	t.Parallel()

	got, e, _ := runLessOrEqual(t, false, func(e *Engine) { e.SetVerify(1) })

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

// TestValues_ComparesNothingWhereARunNeedNotRepeat checks the settings under
// which every test that reaches a mutant runs against it.
func TestValues_ComparesNothingWhereARunNeedNotRepeat(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		setUp func(*Engine)
		args  []string
	}{
		{"shuffle", func(*Engine) {}, []string{"-shuffle=on"}},
		{"race", func(*Engine) {}, []string{"-race"}},
		{"no selection", func(e *Engine) { e.SetTestSelection(false) }, nil},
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

// TestRunners_KeepsTheEarlierKiller checks that a test that killed a mutant
// before runs against it again, although the record says it sees no other
// value.
func TestRunners_KeepsTheEarlierKiller(t *testing.T) {
	t.Parallel()

	sel := &selection{
		units:  []unit{{name: "TestA"}, {name: "TestB"}, {name: "TestC"}},
		passes: map[int][]pass{1: {{unit: 0}, {unit: 1}, {unit: 2}}, 9: {{unit: 2}}},
		valued: true,
	}
	plan := &schemata.Plan{Value: map[int]int{1: 9}}

	for prior, want := range map[string][]string{
		"":      {"TestC"},
		"TestA": {"TestA", "TestC"},
		"TestC": {"TestC"},
		"gone":  {"TestC"},
	} {
		if got := sel.names(sel.runners(plan, 1, 1, prior)); !slices.Equal(got, want) {
			t.Errorf("with %q as the earlier killer: %v, want %v", prior, got, want)
		}
	}
}

// TestSelection_LeavesNoTestOutForItsValuesUntilAllRanTogether checks a
// selection of tests recorded one by one: what each saw alone does not say what
// it sees after the others.
func TestSelection_LeavesNoTestOutForItsValuesUntilAllRanTogether(t *testing.T) {
	t.Parallel()

	units := []unit{{name: "TestA", took: 1}, {name: "TestB", took: 2}, {name: "TestC", took: 3}}
	passed := func(keys ...int) *schemata.Record {
		rec := &schemata.Record{Count: map[int]int64{}}
		for _, key := range keys {
			rec.Count[key] = 1
		}

		return rec
	}
	sel := newSelection(units, []*schemata.Record{passed(1, 9), passed(1), passed(1)})
	plan := &schemata.Plan{ID: map[int]int{0: 1}, Key: map[int]int{0: 1}, Value: map[int]int{1: 9}}
	runners := func() []string { return sel.names(sel.runners(plan, 1, 1, "")) }

	if got := runners(); !slices.Equal(got, []string{"TestA", "TestB", "TestC"}) || !sel.narrows(plan) {
		t.Errorf("before the run of all: %v, narrows %v", got, sel.narrows(plan))
	}

	// After the others, TestC sees another value too.
	sel.addValues(plan, &schemata.Record{Units: map[int]map[string]bool{9: {"TestC": true}}})

	if got := runners(); !slices.Equal(got, []string{"TestA", "TestC"}) {
		t.Errorf("after the run of all: %v, want TestA and TestC", got)
	}

	sel.addValues(plan, &schemata.Record{Global: map[int]bool{9: true}})

	if got := runners(); len(got) != 3 || sel.narrows(plan) {
		t.Errorf("seen outside any test: %v, narrows %v", got, sel.narrows(plan))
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

// TestValues_OneByOne_RecordsTheValuesInOneRunOfAllTests checks that values are
// compared where the tests are recorded one by one, and that the overlay engine
// agrees with what was decided without a run. Only TestEqual sees a <= b differ
// from a < b.
func TestValues_OneByOne_RecordsTheValuesInOneRunOfAllTests(t *testing.T) {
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
