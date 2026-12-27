package execution

import (
	"bytes"
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/execution/internal/verdicts"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

const (
	selectionSrc  = verdicts.SelectionSrc
	selectionTest = verdicts.SelectionTest
)

// mutantAt returns the index of the mutant at the line of src that contains
// where, which changes original into mutated.
func mutantAt(t *testing.T, mutants []mutation.Mutant, src, where, original, mutated string) int {
	t.Helper()

	line := 0

	for i, l := range strings.Split(src, "\n") {
		if strings.Contains(l, where) {
			line = i + 1

			break
		}
	}

	if line == 0 {
		t.Fatalf("no line contains %q", where)
	}

	for i, m := range mutants {
		if m.Line == line && m.Original == original && m.Mutated == mutated {
			return i
		}
	}

	t.Fatalf("no mutant at line %d (%q) changes %q into %q", line, where, original, mutated)

	return 0
}

// selectionRun runs the mutants of the fixture with test selection on or off.
func selectionRun(t *testing.T, bc *analysis.BuildContext, mutants []mutation.Mutant, selecting bool, args ...string) ([]mutation.Result, *Engine, string) {
	t.Helper()

	e := engineFor(t, bc, ModeSchemata, args...)
	e.SetTestSelection(selecting)

	var warnings bytes.Buffer

	e.SetWarnWriter(&warnings)

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	return results, e, warnings.String()
}

// TestSelection_RunsOnlyTheTestsThatReachAMutant checks, for each way a test
// can reach a mutant, which tests were run and how the mutant came out.
func TestSelection_RunsOnlyTheTestsThatReachAMutant(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	results, e, warnings := selectionRun(t, bc, mutants, true)
	if warnings != "" {
		t.Fatalf("unexpected warning: %s", warnings)
	}

	at := func(where, original, mutated string) mutation.Result {
		return results[mutantAt(t, mutants, selectionSrc, where, original, mutated)]
	}

	units := []string{"TestBoot", "TestSet", "TestGet", "TestPar", "TestAsync", "ExampleHello", "TestHello", "FuzzDouble", "TestSpin"}

	cases := []struct {
		name                     string
		where, original, mutated string
		status                   mutation.Status
		killedBy                 string
		// covered lists the tests that run the code, or is nil when every
		// test does.
		covered []string
	}{
		{"init: every test runs it", "return k + 1", "+", "-", mutation.StatusKilled, "TestBoot", nil},
		{"TestMain: every test runs it", "booted = n + 3", "+", "-", mutation.StatusKilled, "TestBoot", nil},
		{"a goroutine is no test: every test runs it", "ch <- k + 1", "+", "-", mutation.StatusKilled, "TestAsync", nil},
		{"a parallel subtest", "return a * 3", "*", "/", mutation.StatusKilled, "TestPar", []string{"TestPar"}},
		{"a fuzz seed", "return x + x", "+", "-", mutation.StatusKilled, "FuzzDouble", []string{"FuzzDouble"}},
		{"no test", "return a + 100", "+", "-", mutation.StatusNotCovered, "", []string{}},
		{"a loop that never ends", "\ti++", "++", "--", mutation.StatusTimedOut, "", []string{"TestSpin"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := at(c.where, c.original, c.mutated)

			if got.Status != c.status || got.KilledBy != c.killedBy {
				t.Errorf("status %s killed by %q (%s); want %s killed by %q", got.Status, got.KilledBy, got.Error, c.status, c.killedBy)
			}

			want := c.covered
			if want == nil {
				want = units
			}

			if !sameSet(got.CoveredBy, want) {
				t.Errorf("covered by %v, want %v", got.CoveredBy, want)
			}
		})
	}

	// An example with an output comment runs, and a literal it prints is
	// caught by the tests that run it.
	hello := at(`func Hello()`, `"hi"`, `""`)
	if hello.Status != mutation.StatusKilled || !sameSet(hello.CoveredBy, []string{"ExampleHello", "TestHello"}) {
		t.Errorf("Hello's literal: %s covered by %v", hello.Status, hello.CoveredBy)
	}

	if stats := e.Stats(); stats.Selected != 1 || stats.SelectionFailures != 0 || stats.NotCovered == 0 {
		t.Errorf("stats = %+v", stats)
	}
}

// unrecordableTest has a test that fails alone, which is found while the sites
// are recorded: the helper writes a subtest, so the tests are recorded one by
// one. TestUse needs TestMake, and does what alone says without it. Its many
// calls would look like a loop to a run that went by what the other tests pass.
const unrecordableTest = `package m

import (
	"testing"
	"time"
)

var made int

//go:noinline
func check(t *testing.T, f func()) { t.Run("case", func(t *testing.T) { f() }) }

func TestMake(t *testing.T) { made = 1 }

func TestAdd(t *testing.T) {
	check(t, func() {
		if Add(1, 2) != 3 {
			t.Fatal("Add")
		}
	})
}

func TestSub(t *testing.T) {
	if Sub(3, 1) != 2 {
		t.Fatal("Sub")
	}
}

func TestUse(t *testing.T) {
	if made != 1 {
		ALONE
	}

	for range 2_000_000 {
		if Same(5, 1) != 5 {
			t.Fatal("TestUse")
		}
	}
}

var _ = time.Sleep
`

// TestSelection_KeepsChoosingWhenATestDoesNotRecordAlone checks that such a
// test is taken to reach everything, while the others are still chosen, and
// that what it does without the tests it needs is no kill.
func TestSelection_KeepsChoosingWhenATestDoesNotRecordAlone(t *testing.T) {
	t.Parallel()

	const src = dependentSrc

	for name, alone := range map[string]string{"it fails alone": `t.Fatal("alone")`, "it hangs alone": `time.Sleep(time.Hour)`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			test := strings.Replace(unrecordableTest, "ALONE", alone, 1)
			bc, mutants := module(t, map[string]string{"a.go": src, "a_test.go": test}, "a.go")

			add := mutantAt(t, mutants, src, "func Add", "+", "-")
			same := mutantAt(t, mutants, src, "func Same", "*", "/")
			caught := mutantAt(t, mutants, src, "func Same", "*", "+")
			sub := mutantAt(t, mutants, src, "func Sub", "-", "+")

			e := engineFor(t, bc, ModeSchemata)
			// Tried first and alone, where it fails whatever the mutant does.
			e.SetPriorKillers(map[string]string{mutants[add].ID: "TestUse"})

			dir := filepath.Dir(mutants[add].FilePath)
			e.SetTracked(map[string][]string{dir: {filepath.Join(dir, "a_test.go")}})

			var warnings bytes.Buffer

			e.SetWarnWriter(&warnings)

			results, err := e.RunAll(context.Background(), mutants, 4, 5, nil)
			if err != nil {
				t.Fatal(err)
			}

			for _, c := range []struct {
				mutant   int
				status   mutation.Status
				killedBy string
				covered  []string
			}{
				{add, mutation.StatusKilled, "TestAdd", []string{"TestAdd", "TestUse"}},
				{sub, mutation.StatusKilled, "TestSub", []string{"TestSub", "TestUse"}},
				{same, mutation.StatusSurvived, "", []string{"TestUse"}},
				{caught, mutation.StatusKilled, "TestUse", []string{"TestUse"}},
			} {
				got := results[c.mutant]
				if got.Status != c.status || got.KilledBy != c.killedBy || !sameSet(got.CoveredBy, c.covered) {
					t.Errorf("%s: %s killed by %q, covered by %v (%s); want %s by %q, covered by %v", mutants[c.mutant].Description,
						got.Status, got.KilledBy, got.CoveredBy, got.Error, c.status, c.killedBy, c.covered)
				}
			}

			// What the test enters is not known, so any function may matter
			// to a verdict it takes part in, and none to a kill without it.
			if !slices.Contains(results[same].Functions, "Sub") || slices.Contains(results[add].Functions, "Sub") {
				t.Errorf("Same's verdict depends on %v, Add's on %v", results[same].Functions, results[add].Functions)
			}

			if stats := e.Stats(); stats.Selected != 1 || stats.SelectionFailures != 0 {
				t.Errorf("stats = %+v", stats)
			}

			if !strings.Contains(warnings.String(), "TestUse does not pass when it is recorded alone") {
				t.Errorf("no reason was given: %q", warnings.String())
			}
		})
	}
}

// sameSet reports whether a and b hold the same strings, in any order.
func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)

	slices.Sort(a)
	slices.Sort(b)

	return slices.Equal(a, b)
}

// TestSelection_OnlyUncoveredSurvivorsChange runs the same mutants with and
// without test selection. Selection may turn a survivor into NOT_COVERED, and
// that is all: a mutant the whole suite kills is still killed, or selection has
// left out a test it needed.
func TestSelection_OnlyUncoveredSurvivorsChange(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	mutants = verdicts.WithoutSharedState(mutants)

	with, _, _ := selectionRun(t, bc, mutants, true)
	without, _, _ := selectionRun(t, bc, mutants, false)

	changed := 0

	for i, m := range mutants {
		a, b := without[i].Status, with[i].Status
		if a == b {
			continue
		}

		changed++

		if a != mutation.StatusSurvived || b != mutation.StatusNotCovered {
			t.Errorf("%d:%d %s %s -> %s: %s without selection, %s with", m.Line, m.Column, m.Description, m.Original, m.Mutated, a, b)
		}
	}

	if changed == 0 {
		t.Error("the fixture has code no test runs, which must come out NOT_COVERED")
	}
}

// TestSelection_StateLeftByAnEarlierTest records a decision. TestGet passes
// alone and after TestSet, but it only fails the mutants of Get and of Set
// after TestSet has left state behind. Every test runs alone, both when the
// sites are recorded and when a mutant is run, so the verdict is the one the
// tests give alone: the mutants survive. Without selection the suite runs in
// one process and kills them. --verify reports exactly such mutants as
// disagreements.
func TestSelection_StateLeftByAnEarlierTest(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	for _, c := range []struct{ where, original, mutated, test string }{
		{"func Get()", "/", "*", "TestGet"},
		{"func Set(", "*", "+", "TestSet"},
	} {
		i := mutantAt(t, mutants, selectionSrc, c.where, c.original, c.mutated)

		with, _, _ := selectionRun(t, bc, mutants[i:i+1], true)
		without, _, _ := selectionRun(t, bc, mutants[i:i+1], false)

		if without[0].Status != mutation.StatusKilled {
			t.Fatalf("%s: the whole suite should kill it: %s", c.where, without[0].Status)
		}

		if with[0].Status != mutation.StatusSurvived || !slices.Equal(with[0].CoveredBy, []string{c.test}) {
			t.Errorf("%s: %s covered by %v; want SURVIVED, covered by %s only", c.where, with[0].Status, with[0].CoveredBy, c.test)
		}
	}
}

// Same is given 1 by its test, so that "*" to "/" changes nothing there. The
// factor is a variable: with a constant 1 the mutant would not be generated.
const dependentSrc = addSrc + `
func Same(x, by int) int { return x * by }
`

const dependentTest = `package m

import "testing"

var made int

func TestMake(t *testing.T) { made = 1 }

// TestUse needs TestMake to have run, and fails alone.
func TestUse(t *testing.T) {
	if made != 1 || Add(1, 2) != 3 || Same(5, 1) != 5 {
		t.Fatal("TestUse")
	}
}
`

// TestSelection_RunsEverythingWhenTheKillerNeedsAnotherTest shows that a test
// that only passes after another is not trusted: the tests ran together when
// the sites were recorded, so nothing said TestUse fails alone, and it fails
// alone with every mutant on, which is no kill. A mutant it appears to kill is
// run against every test of the package instead.
func TestSelection_RunsEverythingWhenTheKillerNeedsAnotherTest(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": dependentSrc, "a_test.go": dependentTest}, "a.go")

	results, e, warnings := selectionRun(t, bc, mutants, true)

	if !strings.Contains(warnings, "TestUse does not pass when it runs alone") {
		t.Errorf("no reason was given: %q", warnings)
	}

	stats := e.Stats()
	if stats.Selected != 1 || stats.SelectionFailures != 0 || stats.Phases[PhaseAlone].Processes != 1 {
		t.Errorf("stats = %+v; want one selection and TestUse run alone once", stats)
	}

	// Not a kill: the original passes the whole suite, and so does the mutant.
	same := results[mutantAt(t, mutants, dependentSrc, "func Same", "*", "/")]
	if same.Status != mutation.StatusSurvived {
		t.Errorf("Same's equivalent mutant: %s, want SURVIVED", same.Status)
	}

	// A kill the whole suite agrees with.
	add := results[mutantAt(t, mutants, dependentSrc, "func Add", "+", "-")]
	if add.Status != mutation.StatusKilled || add.KilledBy != "TestUse" {
		t.Errorf("Add's mutant: %s killed by %q", add.Status, add.KilledBy)
	}
}

// TestSelection_RecordsOneByOneWhenTheStackDoesNotSayWhichTest checks the
// fallback for a subtest that a helper function writes.
func TestSelection_RecordsOneByOneWhenTheStackDoesNotSayWhichTest(t *testing.T) {
	t.Parallel()

	const helperTest = `package m

import "testing"

// check must stay out of line: once inlined into TestAdd, the subtest closure
// is named after TestAdd and the stack would say which test ran.
//
//go:noinline
func check(t *testing.T, f func()) { t.Run("case", func(t *testing.T) { f() }) }

func TestAdd(t *testing.T) {
	check(t, func() {
		if Add(1, 2) != 3 {
			t.Fatal("Add")
		}
	})
}

func TestSub(t *testing.T) {
	if Sub(3, 1) != 2 {
		t.Fatal("Sub")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": helperTest}, "a.go")

	e := engineFor(t, bc, ModeSchemata)

	var notes bytes.Buffer

	e.SetNoteWriter(&notes)

	results, err := e.RunAll(context.Background(), mutants, 2, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(notes.String(), "recorded one by one") || e.Stats().RecordedEach != 1 {
		t.Errorf("notes %q, stats %+v", notes.String(), e.Stats())
	}

	if got := results[mutantAt(t, mutants, addSrc, "func Add", "+", "-")]; got.Status != mutation.StatusKilled || !slices.Equal(got.CoveredBy, []string{"TestAdd"}) {
		t.Errorf("Add's mutant: %s covered by %v", got.Status, got.CoveredBy)
	}
}

// TestSelection_LeavesTheChoiceToTheTestFlags shows -run is not second-guessed.
func TestSelection_LeavesTheChoiceToTheTestFlags(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")

	_, e, warnings := selectionRun(t, bc, mutants, true, "-run", "TestAdd", "-short")

	if !strings.Contains(warnings, "-run selects tests itself") {
		t.Errorf("no note: %q", warnings)
	}

	if stats := e.Stats(); stats.Selected != 0 || stats.NotCovered != 0 {
		t.Errorf("stats = %+v", stats)
	}
}

// TestSelection_StopsALoopWithoutWaitingForTheTimeout runs a mutant that never
// leaves its loop, and expects it to be stopped by the count of its passes, not
// by a timeout.
func TestSelection_StopsALoopWithoutWaitingForTheTimeout(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	i := mutantAt(t, mutants, selectionSrc, "\ti++", "++", "--")

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	// The runs of the mutant alone: building for them takes as long as the
	// machine makes it.
	if took := e.Stats().Phases[PhaseMutants].Time; took > 30*time.Second {
		t.Errorf("took %v: the run waited for the timeout", took)
	}

	got := results[0]
	if got.Status != mutation.StatusTimedOut || !strings.Contains(got.Error, "loop") {
		t.Errorf("status %s (%s), want TIMED_OUT from the loop limit", got.Status, got.Error)
	}
}

// TestSelection_AgreesWithTheOverlay checks the mutants decided with selection
// against their own builds, which TestOverlay_Selection of the package
// overlayverdicts checks against the same file: a mutant no test runs survives
// there.
func TestSelection_AgreesWithTheOverlay(t *testing.T) {
	t.Parallel()

	c := testdata.Selection(t)
	want := c.Verdicts(t)
	got, e := runSchemata(t, c)

	for i, m := range c.Mutants {
		if !sameVerdict(got[i].Status, want[i]) {
			t.Errorf("%d:%d %s: schemata %s (%s), overlay %s\n%s", m.Line, m.Column, m.Description, got[i].Status, got[i].Engine, want[i], got[i].Output)
		}
	}

	if stats := e.Stats(); stats.Switched == 0 || stats.NotCovered == 0 {
		t.Errorf("stats = %+v", stats)
	}
}

// TestSelection_VerifyAgreesWithTheOverlay runs verification on a mutant of each
// verdict selection gives: one no test runs, which the overlay lets survive, one
// killed, one survived and one that loops. None is a disagreement.
func TestSelection_VerifyAgreesWithTheOverlay(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	mutants = []mutation.Mutant{
		mutants[mutantAt(t, mutants, selectionSrc, "return a + 100", "+", "-")],
		mutants[mutantAt(t, mutants, selectionSrc, "return a * 3", "*", "/")],
		mutants[mutantAt(t, mutants, selectionSrc, "for i < n", "<", "!=")],
		mutants[mutantAt(t, mutants, selectionSrc, "\ti++", "++", "--")],
	}

	e := engineFor(t, bc, ModeSchemata)
	e.SetVerify(1000)

	var warnings bytes.Buffer

	e.SetWarnWriter(&warnings)

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i, want := range []mutation.Status{
		mutation.StatusNotCovered, mutation.StatusKilled, mutation.StatusSurvived, mutation.StatusTimedOut,
	} {
		if results[i].Status != want {
			t.Errorf("%s: %s, want %s", results[i].Mutant.Description, results[i].Status, want)
		}
	}

	stats := e.Stats()
	if stats.Verified != len(mutants) || stats.Mismatches != 0 || stats.NotCovered != 1 {
		t.Errorf("stats = %+v\n%s", stats, warnings.String())
	}
}

func TestParseUnits_KeepsTestsExamplesAndFuzzTargets(t *testing.T) {
	out := "setting up\nTestA\nExampleB\nFuzzC\nTestA\nBenchmarkD\nok  \texample.com/m\t0.1s\nTest with spaces\n"

	if got, want := parseUnits(out), []string{"TestA", "ExampleB", "FuzzC"}; !slices.Equal(got, want) {
		t.Errorf("parseUnits = %v, want %v", got, want)
	}
}

func TestRunPattern_MatchesOneNameOnly(t *testing.T) {
	if got, want := runPattern("TestA"), "-test.run=^TestA$"; got != want {
		t.Errorf("runPattern = %q, want %q", got, want)
	}

	// Names are identifiers, but what is not a letter must not become syntax.
	if got, want := runPattern("Test.A+(b)"), `-test.run=^Test\.A\+\(b\)$`; got != want {
		t.Errorf("runPattern = %q, want %q", got, want)
	}
}

func TestSelectionBlocker(t *testing.T) {
	for _, flag := range []string{"-run=X", "-skip", "-fuzz=F", "-bench=.", "-list=."} {
		if selectionBlocker([]string{flag}) == "" {
			t.Errorf("%s leaves the choice of tests to the user", flag)
		}
	}

	if got := selectionBlocker([]string{"-short", "-race", "-count=1"}); got != "" {
		t.Errorf("selectionBlocker = %q", got)
	}
}

func TestNewSelection_OrdersByDurationAndSpreadsGlobalKeys(t *testing.T) {
	units := []unit{{"TestSlow", 3 * time.Second}, {"TestFast", time.Millisecond}, {"TestMid", time.Second}}

	rec := func(counts map[int]int64, global ...int) *schemata.Record {
		r := &schemata.Record{Count: counts, Test: map[int]bool{}, Global: map[int]bool{}}
		for _, k := range global {
			r.Global[k] = true
		}

		return r
	}

	sel := newSelection(units, []*schemata.Record{
		rec(map[int]int64{1: 4, 2: 1}),
		rec(map[int]int64{1: 2, 9: 1}, 9),
		rec(map[int]int64{1: 1}),
	})

	if got, want := sel.names(sel.passes[1]), []string{"TestFast", "TestMid", "TestSlow"}; !slices.Equal(got, want) {
		t.Errorf("key 1: %v, want %v", got, want)
	}

	if got, want := sel.names(sel.passes[2]), []string{"TestSlow"}; !slices.Equal(got, want) {
		t.Errorf("key 2: %v, want %v", got, want)
	}

	// Passed from TestFast outside any test: every test runs it.
	if got := sel.names(sel.passes[9]); len(got) != 3 {
		t.Errorf("a key passed outside a test is run by %v", got)
	}

	if len(sel.passes[3]) != 0 {
		t.Error("a key nobody passed lists a test")
	}
}

func TestLoopLimit_FollowsTheCountAboveAFloor(t *testing.T) {
	if got := loopLimit(1); got != loopFloor {
		t.Errorf("loopLimit(1) = %d, want the floor %d", got, loopFloor)
	}

	if got := loopLimit(1_000_000); got != loopFactor*1_000_000 {
		t.Errorf("loopLimit(1e6) = %d", got)
	}
}

const sharedSrc = `package m

func Dbl(x int) int { return x + x }

func Other() int { return 1 }
`

const sharedTest = `package m

import "testing"

func TestSecond(t *testing.T) {
	if Dbl(2) != 4 {
		t.Fatal("Dbl(2)")
	}
}

func TestFirst(t *testing.T) {
	if Dbl(1) != 2 {
		t.Fatal("Dbl(1)")
	}
}

func TestOther(t *testing.T) {
	if Other() != 1 {
		t.Fatal("Other")
	}
}
`

// TestSelection_RunsTheSelectedTestsInOneProcess checks that a mutant reached by
// several tests starts one process, not one for each, and that the test the
// binary names as the first failure is the one that killed it.
func TestSelection_RunsTheSelectedTestsInOneProcess(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": sharedSrc, "a_test.go": sharedTest}, "a.go")

	i := mutantAt(t, mutants, sharedSrc, "func Dbl", "+", "-")

	results, e, _ := selectionRun(t, bc, mutants[i:i+1], true)

	got := results[0]
	if got.Status != mutation.StatusKilled || !sameSet(got.CoveredBy, []string{"TestFirst", "TestSecond"}) {
		t.Fatalf("status %s covered by %v", got.Status, got.CoveredBy)
	}

	// The tests run in the order of the binary, which is the order they are
	// written in.
	if got.KilledBy != "TestSecond" {
		t.Errorf("killed by %q, want TestSecond, the first of them to fail", got.KilledBy)
	}

	if n := e.Stats().Phases[PhaseMutants].Processes; n != 1 {
		t.Errorf("%d test processes ran with the mutant on, want 1", n)
	}
}

func TestKiller(t *testing.T) {
	out := "--- FAIL: TestB (0.00s)\n    b_test.go:1: no\n--- FAIL: TestA (0.00s)\nFAIL\n"

	cases := []struct {
		name   string
		names  []string
		output string
		want   string
	}{
		{"one test is the killer", []string{"TestA"}, "", "TestA"},
		{"the first failure among the selected", []string{"TestA", "TestB"}, out, "TestB"},
		{"a failure that was not selected is not named", []string{"TestA"}, "--- FAIL: TestZ (0s)\n", "TestA"},
		{"subtests are not tests", []string{"TestA", "TestB"}, "    --- FAIL: TestA/x (0s)\n--- FAIL: TestB (0s)\n", "TestB"},
		{"a crash names nobody", []string{"TestA", "TestB"}, "panic: boom\n", ""},
	}

	for _, c := range cases {
		if got := killer(c.names, c.output); got != c.want {
			t.Errorf("%s: killer = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRunPatternOf(t *testing.T) {
	if got, want := runPatternOf([]string{"TestA"}), "-test.run=^TestA$"; got != want {
		t.Errorf("one name: %q, want %q", got, want)
	}

	if got, want := runPatternOf([]string{"TestA", "Example.B"}), `-test.run=^(TestA|Example\.B)$`; got != want {
		t.Errorf("two names: %q, want %q", got, want)
	}
}
func TestDurations_CountsParallelSubtests(t *testing.T) {
	output := "--- PASS: TestSerial (1.00s)\n    --- PASS: TestSerial/a (0.50s)\n    --- PASS: TestSerial/b/c (0.50s)\n" +
		"--- PASS: TestParallel (0.00s)\n    --- PASS: TestParallel/group (0.00s)\n" +
		"        --- PASS: TestParallel/group/a (2.00s)\n    --- PASS: TestParallel/b (1.00s)\n" +
		"--- SKIP: TestOne (0.25s)\n"

	want := map[string]time.Duration{"TestSerial": time.Second, "TestParallel": 3 * time.Second, "TestOne": 250 * time.Millisecond}

	if got := durations(output); !maps.Equal(got, want) {
		t.Errorf("durations = %v, want %v", got, want)
	}
}

// stepsSrc has a count whose mutants make the test slower.
const stepsSrc = `package m

func Steps() int { return 8 / 2 }
`

// stepsTest spends all of its time in parallel subtests, for which it reports
// none.
const stepsTest = `package m

import (
	"testing"
	"time"
)

func TestSteps(t *testing.T) {
	for _, name := range []string{"a", "b"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			time.Sleep(time.Duration(Steps()) * 250 * time.Millisecond)
		})
	}
}
`

func TestSelection_GivesParallelSubtestsTheTimeTheyTake(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": stepsSrc, "a_test.go": stepsTest}, "a.go")

	// A second without the mutant, four with it.
	i := mutantAt(t, mutants, stepsSrc, "func Steps", "/", "*")

	results, e, warnings := selectionRun(t, bc, mutants[i:i+1], true)
	if warnings != "" || e.Stats().Selected != 1 {
		t.Fatalf("tests were not selected: %s", warnings)
	}

	if got := results[0]; got.Status != mutation.StatusSurvived {
		t.Errorf("status %s (%s), want SURVIVED", got.Status, got.Error)
	}
}

func TestSelectedLimit_IsNeverMoreThanTheWholePackage(t *testing.T) {
	r := &run{e: &Engine{}, timeout: 30}

	// 285 tests recorded one by one, each in a process of its own, add up to
	// far more than they take in one.
	plan := &builtPlan{limit: r.limit(time.Second)}

	if got, want := r.selectedLimit(plan, 12*time.Second), 10*time.Second; got != want {
		t.Errorf("selectedLimit(12s) = %v, want the package's %v", got, want)
	}

	if got, want := r.selectedLimit(plan, 300*time.Millisecond), 3*time.Second; got != want {
		t.Errorf("selectedLimit(300ms) = %v, want %v", got, want)
	}

	if got := r.selectedLimit(&builtPlan{}, 12*time.Second); got != 30*time.Second {
		t.Errorf("with no baseline limit, selectedLimit = %v, want the timeout", got)
	}

	// A process is killed at its limit, so what it takes before its first
	// test comes on top.
	plan.sel = &selection{startup: 3 * time.Second}
	if got, want := r.selectedLimit(plan, 300*time.Millisecond), 6*time.Second; got != want {
		t.Errorf("with a 3s start, selectedLimit(300ms) = %v, want %v", got, want)
	}
}
