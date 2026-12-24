package execution

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/workspace"
)

// runFour runs the mutants of the module with four workers.
func runFour(t *testing.T, files map[string]string) ([]mutation.Result, *Engine) {
	t.Helper()

	bc, mutants := module(t, files, "a.go")
	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	return results, e
}

// TestCopyPool_CheckTime_CountsTheCopiesStillToMake checks that a check of
// copies is expected to take longer by the copies it has to make.
func TestCopyPool_CheckTime_CountsTheCopiesStillToMake(t *testing.T) {
	t.Parallel()

	const run, read, took = 100 * time.Millisecond, 10 * time.Millisecond, time.Second

	for _, tc := range []struct {
		workers, made int
		want          time.Duration
	}{
		{workers: 3, made: 2, want: run + read},
		{workers: 4, made: 2, want: run + read + took},
		{workers: 14, made: 2, want: run + read + took},
		{workers: 4, made: 1, want: run + read + 2*took},
		{workers: 4, made: 8, want: run + read},
	} {
		p := &copyPool{made: tc.made, took: took}
		if got := p.checkTime(run, read, tc.workers); got != tc.want {
			t.Errorf("checkTime with %d workers and %d copies made = %v, want %v", tc.workers, tc.made, got, tc.want)
		}
	}
}

// TestCopyPool_Take_TimesTheFirstCopy checks that the pool knows how long a
// copy of its tree takes.
func TestCopyPool_Take_TimesTheFirstCopy(t *testing.T) {
	t.Parallel()

	const pause = 10 * time.Millisecond

	p := &copyPool{root: t.TempDir(), base: t.TempDir(), copy: func(src, dir, skip string) (*workspace.Tree, error) {
		time.Sleep(pause)

		return workspace.Copy(src, dir, skip)
	}}
	if _, err := p.take(); err != nil {
		t.Fatal(err)
	}

	first := p.took
	if first < pause {
		t.Errorf("took %v, want at least %v", first, pause)
	}

	if _, err := p.take(); err != nil {
		t.Fatal(err)
	}

	if p.took != first {
		t.Errorf("took %v after a second copy, want %v", p.took, first)
	}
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

	bc, mutants := module(t, map[string]string{"a.go": survivor, "a_test.go": test}, "a.go")
	e := engineFor(t, bc, ModeSchemata)

	// What the mutants cost and a run of the tests are a few milliseconds each
	// or half a second, by the machine. A tree that takes an hour to copy makes
	// them cheap on any.
	pool, _, err := e.poolFor(filepath.Dir(mutants[0].FilePath))
	if err != nil {
		t.Fatal(err)
	}

	pool.took = time.Hour

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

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

	results, e := runFour(t, map[string]string{"a.go": src, "a_test.go": test})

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

func pause() { time.Sleep(700 * time.Millisecond) }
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

	bc, mutants := module(t, map[string]string{"a.go": src, "b.go": pause, "a_test.go": test}, "a.go")
	e := engineFor(t, bc, ModeSchemata)

	// A copy that takes a second has the mutants, none of which looks slow,
	// run one at a time on any machine before they turn out to be.
	pool, _, err := e.poolFor(filepath.Dir(mutants[0].FilePath))
	if err != nil {
		t.Fatal(err)
	}

	pool.took = time.Second

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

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

	_, e := runFour(t, map[string]string{"a.go": addSrc, "a_test.go": test})

	stats := e.Stats()
	if stats.RecordedEach != 1 {
		t.Fatalf("%d package(s) recorded one by one, want 1", stats.RecordedEach)
	}

	// The first copy and those that check how many may run at once.
	if got := stats.Phases[PhaseCopy].Processes; got < 4 {
		t.Errorf("%d copy process(es), want copies checked before each test is recorded", got)
	}
}
