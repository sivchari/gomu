package execution

import (
	"slices"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestSelectionStages_SplitsOnlyWhenTheTimesDiffer(t *testing.T) {
	const ms = time.Millisecond

	tests := []struct {
		name    string
		took    []time.Duration
		startup time.Duration
		want    [][]string
	}{
		{
			name: "a suite that is fast overall runs in one process",
			took: []time.Duration{0, 0, 10 * ms, 30 * ms},
		},
		{
			name: "tests that take alike run in one process",
			took: []time.Duration{time.Second, time.Second, time.Second},
		},
		{
			name: "a single test",
			took: []time.Duration{10 * time.Second},
		},
		{
			name: "the quick tests run ahead of the slow one",
			took: []time.Duration{0, 10 * ms, 20 * time.Second},
			want: [][]string{{"T0", "T1"}},
		},
		{
			name:    "a process that is slow to start is not started for a small saving",
			took:    []time.Duration{0, 10 * ms, 2 * time.Second},
			startup: 500 * ms,
		},
		{
			name: "the quickest run ahead of the quick ones",
			took: []time.Duration{10 * ms, 2 * time.Second, 100 * time.Second},
			want: [][]string{{"T0"}, {"T1"}},
		},
		{
			name: "the tests ahead take a small share of the time",
			took: []time.Duration{time.Second, time.Second, time.Second, 16 * time.Second},
			want: [][]string{{"T0", "T1"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sel := &selection{startup: tt.startup}

			var passes []pass

			for i, took := range tt.took {
				sel.units = append(sel.units, unit{name: "T" + string(rune('0'+i)), took: took})
				passes = append(passes, pass{unit: i})
			}

			var got [][]string
			for _, stage := range sel.stages(passes) {
				got = append(got, sel.names(stage))
			}

			if !slices.EqualFunc(got, tt.want, slices.Equal) {
				t.Errorf("stages = %v, want %v", got, tt.want)
			}
		})
	}
}

// quickSrc has a function for each way the tests that run ahead can meet a
// mutant: Add is caught by a quick test, Twice only by the slow one, Same not
// at all, Wait blocks a mutant in a quick test.
//
// The tests of this file also call Same(5, 2) without looking at the result,
// so that they see another value from its mutant and run against it.
const quickSrc = `package m

func Add(a, b int) int { return a + b }

func Twice(a int) int { return a * 2 }

func Same(x, by int) int { return x * by }

func Wait(a, b int) int {
	ch := make(chan int, 1)
	if a+b == 1 {
		ch <- 1
	}

	return <-ch
}
`

// quickTest puts the slow test first, so that in one process every other test
// would wait for it.
const quickTest = `package m

import (
	"testing"
	"time"
)

func TestSlow(t *testing.T) {
	time.Sleep(time.Second)
	Same(5, 2)

	if Add(2, 3) != 5 || Twice(3) != 6 || Same(5, 1) != 5 || Wait(0, 1) != 1 {
		t.Fatal("TestSlow")
	}
}

func TestQuick(t *testing.T) {
	Same(5, 2)

	if Add(1, 2) != 3 || Twice(2) != 4 && Twice(2) < 0 || Same(5, 1) != 5 || Wait(0, 1) != 1 {
		t.Fatal("TestQuick")
	}
}
`

func TestQuickFirst_DecidesWithTheQuickTests(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": quickSrc, "a_test.go": quickTest}, "a.go")

	picked := []mutation.Mutant{
		mutants[mutantAt(t, mutants, quickSrc, "func Add", "+", "-")],
		mutants[mutantAt(t, mutants, quickSrc, "func Twice", "*", "/")],
		mutants[mutantAt(t, mutants, quickSrc, "func Same", "*", "/")],
	}

	results, e, warnings := selectionRun(t, bc, picked, true)
	if warnings != "" {
		t.Fatalf("unexpected warning: %s", warnings)
	}

	want := []struct {
		status   mutation.Status
		killedBy string
	}{
		{mutation.StatusKilled, "TestQuick"},
		{mutation.StatusKilled, "TestSlow"},
		{mutation.StatusSurvived, ""},
	}

	for i, w := range want {
		got := results[i]
		if got.Status != w.status || got.KilledBy != w.killedBy {
			t.Errorf("%s: %s killed by %q, want %s killed by %q", got.Mutant.Description, got.Status, got.KilledBy, w.status, w.killedBy)
		}

		if !sameSet(got.CoveredBy, []string{"TestQuick", "TestSlow"}) {
			t.Errorf("%s: covered by %v", got.Mutant.Description, got.CoveredBy)
		}
	}

	stats := e.Stats()
	if stats.QuickFirst != 1 {
		t.Errorf("QuickFirst = %d, want 1", stats.QuickFirst)
	}

	// Add: the quick test alone. Twice and Same: the quick test and then both.
	if n := stats.Phases[PhaseMutants].Processes; n != 5 {
		t.Errorf("%d test processes ran with a mutant on, want 5", n)
	}
}

func TestQuickFirst_ADeadlockEndsAtTheLimitOfTheQuickTests(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": quickSrc, "a_test.go": quickTest}, "a.go")

	i := mutantAt(t, mutants, quickSrc, "if a+b", "+", "-")

	results, _, _ := selectionRun(t, bc, mutants[i:i+1], true)

	got := results[0]
	if got.Status != mutation.StatusTimedOut {
		t.Fatalf("status %s (%s), want TIMED_OUT", got.Status, got.Error)
	}

	// All the tests would be given ten times the second the slow one takes, at
	// least.
	if limit := 10 * time.Second; time.Duration(got.ExecutionTime)*time.Millisecond >= limit {
		t.Errorf("took %dms: the run waited for the limit of all tests", got.ExecutionTime)
	}
}

// wideSrc has a count whose mutants keep a test waiting for ever.
const wideSrc = `package m

func Ready() int { return 3 - 2 }
`

// wideTest has a test that reports no time, as its parallel subtests take all
// of it, which is longer than the quick tests are given.
const wideTest = `package m

import (
	"testing"
	"time"
)

func TestSlow(t *testing.T) {
	_ = Ready()
	time.Sleep(time.Second)
}

func TestWide(t *testing.T) {
	for _, name := range []string{"a", "b"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_ = Ready()
			time.Sleep(3 * time.Second)
		})
	}
}

func TestReady(t *testing.T) {
	ready := make(chan struct{})
	if Ready() == 1 {
		close(ready)
	}

	<-ready
}
`

func TestQuickFirst_ATestOfParallelSubtestsIsNotQuick(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": wideSrc, "a_test.go": wideTest}, "a.go")

	i := mutantAt(t, mutants, wideSrc, "func Ready", "-", "+")

	results, e, warnings := selectionRun(t, bc, mutants[i:i+1], true)
	if warnings != "" || e.Stats().Selected != 1 {
		t.Fatalf("tests were not selected: %s", warnings)
	}

	got := results[0]
	if got.Status != mutation.StatusTimedOut {
		t.Fatalf("status %s (%s), want TIMED_OUT", got.Status, got.Error)
	}

	if n := e.Stats().QuickFirst; n != 1 {
		t.Errorf("%d mutants decided by the quick tests, want 1", n)
	}

	// All the tests would be given ten times the four seconds they take, at
	// least.
	if limit := 30 * time.Second; time.Duration(got.ExecutionTime)*time.Millisecond >= limit {
		t.Errorf("took %dms: the run waited for the limit of all tests", got.ExecutionTime)
	}
}

// quickDependentTest has a quick test that fails unless the slow one ran before
// it, and a slow one whose work the quick one needs to see the mutant of Dbl.
const quickDependentTest = `package m

import (
	"testing"
	"time"
)

var made, seen int

func TestSlow(t *testing.T) {
	time.Sleep(time.Second)

	made, seen = 1, Dbl(3)
	Same(5, 2)

	if Same(5, 1) != 5 {
		t.Fatal("TestSlow")
	}
}

func TestQuick(t *testing.T) {
	Same(5, 2)

	if made != 1 || Same(5, 1) != 5 || Dbl(3) != seen || seen != 6 {
		t.Fatal("TestQuick")
	}
}
`

const quickDependentSrc = `package m

func Same(x, by int) int { return x * by }

func Dbl(a int) int { return a + a }
`

// TestQuickFirst_ATestThatNeedsASlowOneKillsNothingAlone checks that tests run
// ahead of the others are believed only when they pass without the mutant, and
// that the run of all tests still follows, in the order of the binary.
func TestQuickFirst_ATestThatNeedsASlowOneKillsNothingAlone(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": quickDependentSrc, "a_test.go": quickDependentTest}, "a.go")

	picked := []mutation.Mutant{
		mutants[mutantAt(t, mutants, quickDependentSrc, "func Same", "*", "/")],
		mutants[mutantAt(t, mutants, quickDependentSrc, "func Dbl", "+", "-")],
	}

	results, e, _ := selectionRun(t, bc, picked, true)

	if got := results[0]; got.Status != mutation.StatusSurvived {
		t.Errorf("Same's equivalent mutant: %s killed by %q, want SURVIVED", got.Status, got.KilledBy)
	}

	if got := results[1]; got.Status != mutation.StatusKilled || got.KilledBy != "TestQuick" {
		t.Errorf("Dbl's mutant: %s killed by %q, want KILLED by TestQuick", got.Status, got.KilledBy)
	}

	if n := e.Stats().QuickFirst; n != 0 {
		t.Errorf("QuickFirst = %d, want 0", n)
	}
}

// quickDirtyTest passes as a whole: the slow test cleans up what TestDirty
// leaves behind before TestClean looks. Without the slow test between them
// TestClean fails, though it passes alone.
const quickDirtyTest = `package m

import (
	"testing"
	"time"
)

var dirty int

func TestDirty(t *testing.T) {
	dirty = 1
	Same(5, 2)

	if Same(5, 1) != 5 {
		t.Fatal("TestDirty")
	}
}

func TestSlow(t *testing.T) {
	time.Sleep(time.Second)

	dirty = 0
	Same(5, 2)

	if Same(5, 1) != 5 {
		t.Fatal("TestSlow")
	}
}

func TestClean(t *testing.T) {
	Same(5, 2)

	if dirty != 0 || Same(5, 1) != 5 {
		t.Fatal("TestClean")
	}
}
`

// TestQuickFirst_TestsThatFailWithoutTheOthersKillNothing checks that a
// failure of the tests run ahead counts only if they pass without the mutant.
func TestQuickFirst_TestsThatFailWithoutTheOthersKillNothing(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": quickDependentSrc, "a_test.go": quickDirtyTest}, "a.go")

	i := mutantAt(t, mutants, quickDependentSrc, "func Same", "*", "/")

	results, e, _ := selectionRun(t, bc, mutants[i:i+1], true)

	if got := results[0]; got.Status != mutation.StatusSurvived {
		t.Errorf("Same's equivalent mutant: %s killed by %q, want SURVIVED", got.Status, got.KilledBy)
	}

	if n := e.Stats().Phases[PhaseAlone].Processes; n != 1 {
		t.Errorf("%d runs without the mutant, want the tests run ahead once", n)
	}
}
