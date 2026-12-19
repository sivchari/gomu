package execution

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

// selectionSrc has a site for each way a test can come to run code: through
// init and TestMain (every test runs it), through a goroutine, a parallel
// subtest, an example and a fuzz seed, through state an earlier test left, and
// through none at all.
const selectionSrc = `package m

var cfg = initCfg()

func initCfg() int {
	k := 4

	return k + 1
}

var booted int

func setup() {
	n := 2
	booted = n + 3
}

var state int

func Set(v int) { state = v * 2 }

func Get() int { return state / 2 }

func Par(a int) int { return a * 3 }

func Async() int {
	ch := make(chan int)
	k := 5

	go func() { ch <- k + 1 }()

	return <-ch
}

func Hello() string { return "hi" }

func Double(x int) int { return x + x }

func Never(a int) int { return a + 100 }

func Spin(n int) int {
	i := 0
	for i < n {
		i++
	}

	return i
}
`

const selectionTest = `package m

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	setup()
	os.Exit(m.Run())
}

func TestBoot(t *testing.T) {
	if booted != 5 || cfg != 5 {
		t.Fatalf("booted %d, cfg %d", booted, cfg)
	}
}

func TestSet(t *testing.T) { Set(3) }

// TestGet passes alone, where state is 0, and with TestSet before it, where
// state is 6, so it can only tell the mutant of Get from the original after
// TestSet has run.
func TestGet(t *testing.T) {
	if Get()*2 != state {
		t.Fatalf("Get() = %d, state %d", Get(), state)
	}
}

func TestPar(t *testing.T) {
	t.Run("a", func(t *testing.T) {
		t.Parallel()

		if Par(2) != 6 {
			t.Fatal("Par")
		}
	})
}

func TestAsync(t *testing.T) {
	if Async() != 6 {
		t.Fatal("Async")
	}
}

func ExampleHello() {
	fmt.Println(Hello())
	// Output: hi
}

func TestHello(t *testing.T) {
	if Hello() != "hi" {
		t.Fatal("Hello")
	}
}

func FuzzDouble(f *testing.F) {
	f.Add(2)
	f.Fuzz(func(t *testing.T, x int) {
		if Double(x) != 2*x {
			t.Fatal("Double")
		}
	})
}

func TestSpin(t *testing.T) {
	if Spin(10) != 10 {
		t.Fatal("Spin")
	}
}
`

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

// withoutSharedState drops the mutants of Set and Get, which only a test that
// runs after TestSet can tell from the original; they are the subject of
// TestSelection_StateLeftByAnEarlierTest.
func withoutSharedState(mutants []mutation.Mutant) []mutation.Mutant {
	var lines []int

	for i, l := range strings.Split(selectionSrc, "\n") {
		if strings.HasPrefix(l, "func Set(") || strings.HasPrefix(l, "func Get(") {
			lines = append(lines, i+1)
		}
	}

	return slices.DeleteFunc(slices.Clone(mutants), func(m mutation.Mutant) bool { return slices.Contains(lines, m.Line) })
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
	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	mutants = withoutSharedState(mutants)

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

const dependentTest = `package m

import "testing"

var made int

func TestMake(t *testing.T) { made = 1 }

// TestUse needs TestMake to have run, and fails alone.
func TestUse(t *testing.T) {
	if made != 1 || Add(1, 2) != 3 {
		t.Fatal("TestUse")
	}
}
`

// TestSelection_GivesUpWhenATestFailsAlone shows that a package whose tests
// depend on each other is run the way it always was, and says why.
func TestSelection_GivesUpWhenATestFailsAlone(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": dependentTest}, "a.go")

	results, e, warnings := selectionRun(t, bc, mutants, true)

	if !strings.Contains(warnings, "TestUse does not pass when it runs alone") {
		t.Errorf("no reason was given: %q", warnings)
	}

	if stats := e.Stats(); stats.Selected != 0 || stats.SelectionFailures != 1 {
		t.Errorf("stats = %+v", stats)
	}

	for _, r := range results {
		if r.Status == mutation.StatusNotCovered || len(r.CoveredBy) != 0 {
			t.Errorf("%s %s: %s covered by %v; every test should have run", r.Mutant.Original, r.Mutant.Mutated, r.Status, r.CoveredBy)
		}
	}

	if got := results[mutantAt(t, mutants, addSrc, "func Add", "+", "-")]; got.Status != mutation.StatusKilled {
		t.Errorf("Add's mutant: %s", got.Status)
	}
}

// TestSelection_LeavesTheChoiceToTheTestFlags shows -run is not second-guessed.
func TestSelection_LeavesTheChoiceToTheTestFlags(t *testing.T) {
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
// leaves its loop under a timeout of a minute that is not shortened by the
// time the tests take, and expects TIMED_OUT in a fraction of it.
func TestSelection_StopsALoopWithoutWaitingForTheTimeout(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	i := mutantAt(t, mutants, selectionSrc, "\ti++", "++", "--")

	e := engineFor(t, bc, ModeSchemata)
	e.SetFixedTimeout(true)

	start := time.Now()

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("took %v: the run waited for the timeout", took)
	}

	got := results[0]
	if got.Status != mutation.StatusTimedOut || !strings.Contains(got.Error, "loop") {
		t.Errorf("status %s (%s), want TIMED_OUT from the loop limit", got.Status, got.Error)
	}
}

// TestSelection_VerifyAgreesWithTheOverlay checks the mutants decided with
// selection against their own builds: a mutant no test runs survives there.
func TestSelection_VerifyAgreesWithTheOverlay(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	mutants = withoutSharedState(mutants)

	e := engineFor(t, bc, ModeSchemata)
	e.SetVerify(1000)

	var warnings bytes.Buffer

	e.SetWarnWriter(&warnings)

	if _, err := e.RunAll(context.Background(), mutants, 4, 60, nil); err != nil {
		t.Fatal(err)
	}

	stats := e.Stats()
	if stats.Verified == 0 || stats.Mismatches != 0 || stats.NotCovered == 0 {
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
