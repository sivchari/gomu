package execution

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// runFour runs the mutants of the module with four workers.
func runFour(t *testing.T, files map[string]string) ([]mutation.Mutant, []mutation.Result, *Engine) {
	t.Helper()

	bc, mutants := module(t, files, "a.go")
	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	return mutants, results, e
}

// TestRunAll_CheapMutantsRunInOneCopy checks that mutants that cost less than
// checking copies for several processes are run in one, which the run that
// records the tests has shown to do what the source directory does. What a
// mutant writes still reaches neither the next one nor the source.
func TestRunAll_CheapMutantsRunInOneCopy(t *testing.T) {
	t.Parallel()

	test := `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if _, err := os.Stat("left"); err == nil {
		t.Fatal("a file another run left")
	}
	if Add(1, 2) != 3 {
		os.WriteFile("left", nil, 0o600)
		t.Fatal("wrong")
	}
}
`

	mutants, results, e := runFour(t, map[string]string{"a.go": survivor, "a_test.go": test})

	stats := e.Stats()
	for phase, want := range map[Phase]int{PhaseBaseline: 1, PhaseCopy: 1, PhaseRecord: 1} {
		if got := stats.Phases[phase].Processes; got != want {
			t.Errorf("%d %s process(es), want %d", got, phase, want)
		}
	}

	killed, survived := 0, 0

	for _, r := range results {
		switch r.Status {
		case mutation.StatusKilled:
			killed++
		case mutation.StatusSurvived, mutation.StatusNotCovered:
			survived++
		}

		if r.ExitCode != 0 && r.Status != mutation.StatusKilled {
			t.Errorf("%s: %s, %s", r.Mutant.Description, r.Status, r.Output)
		}
	}

	if killed == 0 || survived == 0 {
		t.Errorf("%d killed and %d survived: %+v", killed, survived, results)
	}

	if _, err := os.Stat(filepath.Join(filepath.Dir(mutants[0].FilePath), "left")); err == nil {
		t.Error("a mutant's test wrote into the source directory")
	}
}

// TestRunAll_CostlyMutantsGetSeveralCopies checks that mutants whose tests take
// long are run in several copies, checked as before by running the tests in
// them at once.
func TestRunAll_CostlyMutantsGetSeveralCopies(t *testing.T) {
	t.Parallel()

	src := `package m

func A(a, b int) int { return a + b }
func B(a, b int) int { return a - b }
func C(a, b int) int { return a * b }
func D(a, b int) int { return a + b }
func E(a, b int) int { return a - b }
func F(a, b int) int { return a * b }
`
	test := `package m

import (
	"testing"
	"time"
)

func TestAll(t *testing.T) {
	time.Sleep(time.Second)
	if A(2, 3) != 5 || B(5, 3) != 2 || C(2, 3) != 6 || D(2, 3) != 5 || E(5, 3) != 2 || F(2, 3) != 6 {
		t.Fatal("wrong")
	}
}
`

	_, results, e := runFour(t, map[string]string{"a.go": src, "a_test.go": test})

	if got := e.Stats().Phases[PhaseCopy].Processes; got < 4 {
		t.Errorf("%d copy process(es), want the run of the first copy and those of the check", got)
	}

	for _, r := range results {
		if r.Status != mutation.StatusKilled {
			t.Errorf("%s: %s, want KILLED", r.Mutant.Description, r.Status)
		}
	}
}

// TestRunAll_MutantsThatTurnOutSlowGetSeveralCopies runs mutants that nothing
// says will be slow: once they have taken more than a check of copies would,
// the rest is run in several.
func TestRunAll_MutantsThatTurnOutSlowGetSeveralCopies(t *testing.T) {
	t.Parallel()

	// What takes long is in a file that is not mutated, which leaves few enough
	// mutants for the first runs to be made at once.
	src := `package m

func A(n int) { if n > 5 { pause() } }
func B(n int) { if n > 5 { pause() } }
func C(n int) { if n > 5 { pause() } }
func D(n int) { if n > 5 { pause() } }
`
	pause := `package m

import "time"

func pause() { time.Sleep(1500 * time.Millisecond) }
`
	test := `package m

import "testing"

func TestAll(t *testing.T) {
	A(1)
	B(1)
	C(1)
	D(1)
}
`

	mutants, results, e := runFour(t, map[string]string{"a.go": src, "b.go": pause, "a_test.go": test})

	if len(mutants) > maxTrialMutants {
		t.Fatalf("%d mutants, more than the first runs are made at once for", len(mutants))
	}

	if got := e.Stats().Phases[PhaseCopy].Processes; got < 4 {
		t.Errorf("%d copy process(es), want the run of the first copy and those of the check", got)
	}

	for _, r := range results {
		if r.Status != mutation.StatusSurvived && r.Status != mutation.StatusNotCovered {
			t.Errorf("%s: %s, want SURVIVED", r.Mutant.Description, r.Status)
		}
	}
}

// TestRunAll_FewWorkersDoNotRunTestsAtOnce checks that with fewer workers than
// the first runs of a package take when made at once, no more run than asked.
func TestRunAll_FewWorkersDoNotRunTestsAtOnce(t *testing.T) {
	t.Parallel()

	shared := t.TempDir()
	test := `package m

import (
	"os"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	lock := ` + strconv.Quote(filepath.Join(shared, "lock")) + `
	if err := os.Mkdir(lock, 0o700); err != nil {
		os.WriteFile(` + strconv.Quote(filepath.Join(shared, "overlap")) + `, nil, 0o600)
	} else {
		defer os.Remove(lock)
		time.Sleep(200 * time.Millisecond)
	}
	if Add(1, 2) != 3 {
		t.Error("wrong")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": survivor, "a_test.go": test}, "a.go")

	if _, err := engineFor(t, bc, ModeSchemata).RunAll(context.Background(), mutants, 1, 60, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(shared, "overlap")); err == nil {
		t.Error("two processes of the tests ran at once with one worker")
	}
}

// TestRunAll_TestsRecordedOneByOneAreNotRunOneAtATime checks that where the
// run that records all tests cannot tell them apart, the runs that record each
// are not held to the one copy the first runs checked.
func TestRunAll_TestsRecordedOneByOneAreNotRunOneAtATime(t *testing.T) {
	t.Parallel()

	// A subtest that a helper writes does not say which test it is part of.
	test := `package m

import "testing"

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

	_, _, e := runFour(t, map[string]string{"a.go": addSrc, "a_test.go": test})

	stats := e.Stats()
	if stats.RecordedEach != 1 {
		t.Fatalf("%d package(s) recorded one by one, want 1", stats.RecordedEach)
	}

	// The first copy and those that check how many may run at once.
	if got := stats.Phases[PhaseCopy].Processes; got < 4 {
		t.Errorf("%d copy process(es), want copies checked before each test is recorded", got)
	}
}
