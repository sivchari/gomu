//go:build unix

package execution

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

// Shell code for the script of a killer: what it records as passing the sites
// of both mutants and the function that holds them, what it says when it
// passes, and how it takes a mutant.
const (
	recordsBoth = `for key in 1 2 100; do echo "1 U $key TestA" >>"${GOMU_RECORD#*:}"; done`
	passesAlone = `echo '--- PASS: TestA (0.00s)'`

	// The mutant on is n:<id>:<loop limit>, and none is n:0.
	killsBoth = `
case "$phase ${GOMU_ACTIVE:-}" in
record*) ` + recordsBoth + `; ` + passesAlone + ` ;;
*' n:0') ` + passesAlone + ` ;;
*) exit 1 ;;
esac`
)

// newAloneRun is a fakeRun of two mutants of the function Add that the test
// TestA killed in an earlier run, in a package whose tests need not run.
func newAloneRun(t *testing.T, behavior string) *fakeRun {
	t.Helper()

	f := newFakeRun(t, behavior)
	f.switchMutants(2)
	f.r.selecting = true
	f.plan.rewritten.FuncFirst, f.plan.rewritten.Funcs = 100, []string{"Add"}
	f.e.SetBaselineOptional([]string{f.g.dir})

	killers := map[string]string{}

	for k, id := range []string{"first", "second"} {
		f.r.mutants[k] = mutation.Mutant{ID: id, Function: "Add"}
		killers[id] = storedKiller
	}

	f.e.SetPriorKillers(killers)

	return f
}

// undecided fails unless neither mutant was given a verdict.
func (f *fakeRun) undecided(t *testing.T, left []int) {
	t.Helper()

	if !slices.Equal(left, []int{0, 1}) || slices.Contains(f.g.done, true) || f.r.results[0].Status != "" ||
		len(f.plan.ids) != 2 || f.e.Stats().KillerFirst != 0 {
		t.Errorf("left %v, done %v, results %+v; want both mutants left to run", left, f.g.done, f.r.results)
	}
}

func TestKillAlone_StopsAtTheFirstMutantItsKillerLeaves(t *testing.T) {
	t.Parallel()

	f := newAloneRun(t, `case "${GOMU_ACTIVE:-}" in n:2:*) exit 0 ;; esac`+killsBoth)

	if left := f.r.killAlone(f.g, f.plan, []int{0, 1}); !slices.Equal(left, []int{1}) {
		t.Errorf("left to run: %v, want the second mutant", left)
	}

	got := f.r.results[0]
	if got.Status != mutation.StatusKilled || got.KilledBy != storedKiller || got.Engine != string(ModeSchemata) ||
		!slices.Equal(got.CoveredBy, []string{storedKiller}) || !slices.Equal(got.Functions, []string{"Add"}) {
		t.Errorf("verdict = %+v, want killed by TestA alone, which entered Add", got)
	}

	if !slices.Equal(f.g.done, []bool{true, false}) || f.r.results[1].Status != "" {
		t.Errorf("done %v, second %+v; want only the first decided", f.g.done, f.r.results[1])
	}

	if _, left := f.plan.ids[0]; left || f.e.Stats().KillerFirst != 1 || f.e.Stats().Switched != 1 {
		t.Errorf("ids %v, stats %+v; want the first mutant counted and not to run again", f.plan.ids, f.e.Stats())
	}

	// The package's own runs decide how its processes are kept apart, and
	// nothing was written that they would have to be told of.
	if s := f.e.isolationOf(f.g.dir); s != nil {
		t.Errorf("isolation = %+v, want it left to the runs that follow", s)
	}

	if _, kept := f.e.keptSource(f.g.dir); kept {
		t.Error("the source is held against tests that wrote nothing to it")
	}
}

func TestKillAlone_KillerIsCheckedOnceForAllItDecides(t *testing.T) {
	t.Parallel()

	f := newAloneRun(t, `echo "$phase ${GOMU_ACTIVE:--} $*" >>"$log.args"`+killsBoth)

	if left := f.r.killAlone(f.g, f.plan, []int{0, 1}); len(left) != 0 {
		t.Errorf("left to run: %v, want none", left)
	}

	for i, id := range []string{"first", "second"} {
		if got := f.r.results[i]; got.Status != mutation.StatusKilled || got.Mutant.ID != id {
			t.Errorf("verdict %d = %s of %q, want %q killed", i, got.Status, got.Mutant.ID, id)
		}
	}

	data, err := os.ReadFile(f.log + ".args")
	if err != nil {
		t.Fatal(err)
	}

	runs := map[string]int{}

	for line := range strings.Lines(string(data)) {
		phase, rest, _ := strings.Cut(line, " ")
		if active, _, _ := strings.Cut(rest, " "); active == "n:0" {
			phase = "unmutated"
		}

		runs[phase]++

		if !strings.Contains(line, "-test.run=^TestA$") {
			t.Errorf("a run of more than the killer: %s", line)
		}
	}

	// Once recording, once to see that it still passes, and once per mutant.
	if want := map[string]int{"record": 1, "unmutated": 1, "copy": 2}; !maps.Equal(runs, want) {
		t.Errorf("runs = %v, want %v", runs, want)
	}
}

func TestKillAlone_TestsThatWriteTheSourceDecideNothing(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"and kill":    `case "${GOMU_ACTIVE:-}" in n:1:*) : >"$src/made" ;; esac`,
		"and survive": `case "${GOMU_ACTIVE:-}" in n:1:*) : >"$src/made"; exit 0 ;; esac`,
	}

	for name, writes := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newAloneRun(t, writes+killsBoth)

			f.undecided(t, f.r.killAlone(f.g, f.plan, []int{0, 1}))

			// The runs that follow are still to see that the tests write there.
			before, kept := f.e.keptSource(f.g.dir)
			if !kept {
				t.Fatal("the source as it was is not kept")
			}

			if changed, err := before.ChangedFiles(); err != nil || !slices.Contains(changed, filepath.Join("p", "made")) {
				t.Errorf("changed since before the runs: %q, %v; want the file they made", changed, err)
			}
		})
	}
}

func TestKillAlone_KillerThatProvesNothingDecidesNothing(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		behavior string
		mutants  bool // whether the killer is run against one
	}{
		"does not pass without a mutant": {behavior: `if [ $phase = record ]; then exit 1; fi; ` + passesAlone},
		"does not reach the mutant":      {behavior: `if [ $phase = record ]; then ` + passesAlone + `; exit 0; fi` + "\nexit 1"},
		"survives": {
			behavior: `if [ $phase = record ]; then ` + recordsBoth + `; fi; ` + passesAlone,
			mutants:  true,
		},
		"fails once the mutant is off again": {
			behavior: `case "${GOMU_ACTIVE:-}" in n:0) exit 1 ;; esac` + killsBoth,
			mutants:  true,
		},
		// Root reads it all the same, and the mutant survives there.
		"survives and may leave the source unreadable": {
			behavior: `case "${GOMU_ACTIVE:-}" in n:1:*) mkdir "$src/locked"; chmod 000 "$src/locked"; exit 0 ;; esac` + killsBoth,
			mutants:  true,
		},
		"runs no test against the mutant": {
			behavior: `case "${GOMU_ACTIVE:-}" in n:1:*) echo 'testing: warning: no tests to run'; exit 0 ;; esac` + killsBoth,
			mutants:  true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newAloneRun(t, tt.behavior)

			f.undecided(t, f.r.killAlone(f.g, f.plan, []int{0, 1}))

			if ran := len(f.runs(t, "copy")) > 0; ran != tt.mutants {
				t.Errorf("run against a mutant: %v, want %v", ran, tt.mutants)
			}
		})
	}
}

func TestKillAlone_RunsNothingWhereItCannot(t *testing.T) {
	t.Parallel()

	tests := map[string]func(t *testing.T, f *fakeRun){
		"the run is verified": func(_ *testing.T, f *fakeRun) { f.e.verify = 1 },
		"no module": func(t *testing.T, f *fakeRun) {
			f.g.dir = t.TempDir()
			f.e.SetBaselineOptional([]string{f.g.dir})
		},
		"a source that cannot be read": func(t *testing.T, f *fakeRun) {
			pool, _, err := f.e.poolFor(f.g.dir)
			if err != nil {
				t.Fatal(err)
			}

			pool.root = filepath.Join(pool.root, "gone")
		},
		"no file for the record": func(_ *testing.T, f *fakeRun) {
			f.g.stageDir = filepath.Join(f.g.stageDir, "gone")
		},
	}

	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newAloneRun(t, killsBoth)
			breakIt(t, f)

			f.undecided(t, f.r.killAlone(f.g, f.plan, []int{0, 1}))

			if data, err := os.ReadFile(f.log); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the tests ran: %q, %v", data, err)
			}

			// A snapshot that was never taken is not one to judge writes by.
			if _, kept := f.e.keptSource(f.g.dir); kept {
				t.Error("a source was kept for the runs that follow")
			}
		})
	}
}

func TestRecordAlone_OnlyAPassingRunOfTheTestCounts(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		behavior string
		passes   bool
	}{
		"passes":     {behavior: `sleep .1; ` + passesAlone, passes: true},
		"is skipped": {behavior: `echo '--- SKIP: TestA (0.00s)'`},
		"records nothing readable": {
			behavior: `: >"${GOMU_RECORD#*:}"; ` + passesAlone,
		},
		// A run that stops itself leaves a record that reads as a whole one.
		"stops before it passes": {behavior: `exit 89`},
		"stops after it passes":  {behavior: passesAlone + `; exit 89`},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newAloneRun(t, `if [ $phase = record ]; then `+recordsBoth+`; `+tt.behavior+`; fi`)

			sel := f.r.recordAlone(f.g, f.plan, storedKiller)
			if (sel != nil) != tt.passes {
				t.Fatalf("recordAlone() = %+v, passing %v", sel, tt.passes)
			}

			// The time limit of the mutants' runs comes from this.
			if sel != nil && sel.units[0].took < 100*time.Millisecond {
				t.Errorf("took %v, want the 100ms of the run at least", sel.units[0].took)
			}
		})
	}
}

// TestRecordAlone_HigherBoundStartsTheRecordAgain has the first run stopped for
// its memory, after it has recorded a site.
func TestRecordAlone_HigherBoundStartsTheRecordAgain(t *testing.T) {
	t.Parallel()

	f := newAloneRun(t, `
if [ $phase = record ]; then
	ls -l "${GOMU_RECORD#*:}" | cut -c1-10 >>"$log.mode"
	if [ "${GOMU_MEMORY_LIMIT:-0}" -lt 1000000000 ]; then
		echo "1 U 2 TestA" >>"${GOMU_RECORD#*:}"
		echo 'gomu: the process held more memory than allowed'
		exit 88
	fi
	echo "1 U 1 TestA" >>"${GOMU_RECORD#*:}"
	`+passesAlone+`
fi`)

	sel := f.r.recordAlone(f.g, f.plan, storedKiller)
	if sel == nil {
		t.Fatalf("recordAlone() = nil; runs %v", f.runs(t, "record"))
	}

	if len(sel.passes[1]) != 1 || len(sel.passes[2]) != 0 {
		t.Errorf("passes = %v, want only what the run that passed recorded", sel.passes)
	}

	runs := f.runs(t, "record")
	if len(runs) != 2 || runs[0].memory != "268435456" || runs[1].memory != "1073741824" {
		t.Errorf("record runs = %v, want the second with four times the bound", runs)
	}

	mode, err := os.ReadFile(f.log + ".mode")
	if want := "-rw-------\n-rw-------\n"; err != nil || string(mode) != want {
		t.Errorf("records = %q, %v; want each the user's alone", mode, err)
	}
}

func TestPassesUnmutated_BoundedAndOnlyAPassCounts(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		behavior string
		want     bool
	}{
		"passes":                  {behavior: passesAlone, want: true},
		"runs no test":            {behavior: `:`},
		"fails after the passing": {behavior: passesAlone + `; exit 1`},
		"fails before it":         {behavior: `exit 1`},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newAloneRun(t, tt.behavior)
			f.e.memory.Store(f.g.dir, int64(123456789))

			if got := f.r.passesUnmutated(f.g, f.plan, storedKiller); got != tt.want {
				t.Errorf("passesUnmutated() = %v, want %v", got, tt.want)
			}

			if runs := f.runs(t, "baseline"); len(runs) != 1 || runs[0].memory != "123456789" {
				t.Errorf("runs = %v, want one, under the bound of the mutants", runs)
			}
		})
	}
}
