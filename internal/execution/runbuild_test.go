package execution

import (
	"context"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/compilecheck"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

// The tests in this file build a package for real, one as small as will do:
// what run.build decides cannot be reached without a test binary of it.

// runBuilt runs the one mutant with two workers, which keeps the first runs of
// the package apart. It stops a run that builds the package a third time, or
// keeps running its baseline, since such a run would never end.
func runBuilt(t *testing.T, e *Engine, mutants []mutation.Mutant) mutation.Result {
	t.Helper()

	e.SetWarnWriter(io.Discard)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				// A run that ends starts a handful of baselines at most.
				if s := e.Stats(); s.Builds > 2 || s.Phases[PhaseBaseline].Processes > 20 {
					cancel()
				}
			}
		}
	}()

	results, err := e.RunAll(ctx, mutants, 2, 60, nil)
	if err != nil {
		s := e.Stats()
		t.Fatalf("built %d times, %d baselines: %v", s.Builds, s.Phases[PhaseBaseline].Processes, err)
	}

	return results[0]
}

// noStageLeft fails if a package's test binary was left behind.
func noStageLeft(t *testing.T, e *Engine) {
	t.Helper()

	left, err := filepath.Glob(filepath.Join(e.overlay.baseDir, "pkg_*"))
	if err != nil || len(left) != 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
}

// TestBuild_NamesThatComparisonsChange_BuiltAgainWithout has a test that checks
// the name of a function literal, which the comparisons of values change. The
// values are compared only where the recording of a selection can say something.
func TestBuild_NamesThatComparisonsChange_BuiltAgainWithout(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": namesSrc, "a_test.go": namesTest}, "a.go")
	// Its values are compared where the literal that follows is renamed.
	i := mutantAt(t, mutants, namesSrc, "if limit", ">", "!=")

	tests := map[string]struct {
		everyTest bool // no selection
		args      []string
		builds    int
	}{
		"compared":             {builds: 2},
		"shuffled":             {args: []string{"-shuffle=1"}, builds: 1},
		"every test":           {everyTest: true, builds: 1},
		"every test, shuffled": {everyTest: true, args: []string{"-shuffle=1"}, builds: 1},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			e := engineFor(t, bc, ModeSchemata, tt.args...)
			e.SetTestSelection(!tt.everyTest)

			got := runBuilt(t, e, mutants[i:i+1])

			stats := e.Stats()
			if got.Status != mutation.StatusKilled || stats.Builds != tt.builds || stats.Switched != 1 || stats.Overlaid != 0 {
				t.Errorf("%s (%s); built %d times, %d switched, %d on their own; want killed, switched after %d builds",
					got.Status, got.Error, stats.Builds, stats.Switched, stats.Overlaid, tt.builds)
			}

			// The package that is built again has its tests selected anew.
			if want := !tt.everyTest; (stats.Selected == 1) != want {
				t.Errorf("%d packages selected, want selection %v", stats.Selected, want)
			}

			noStageLeft(t, e)
		})
	}
}

func TestBuild_TestsThatFailWithMutantsSwitchedIn_BuiltOnTheirOwn(t *testing.T) {
	t.Parallel()

	const test = `package m

import (
	"os"
	"testing"
)

func TestUnswitched(t *testing.T) {
	if os.Getenv("GOMU_ACTIVE") != "" {
		t.Fatal("a mutant can be switched on")
	}

	if Less(2, 2) {
		t.Fatal("Less")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": test}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")
	e := engineFor(t, bc, ModeSchemata)

	got := runBuilt(t, e, mutants[i:i+1])

	stats := e.Stats()
	if got.Status != mutation.StatusKilled || stats.Overlaid != 1 || stats.Builds != 2 {
		t.Fatalf("%s (%s); built %d times, %d on their own; want killed on its own after a second build",
			got.Status, got.Error, stats.Builds, stats.Overlaid)
	}

	if reason := stats.Fallbacks[0].Reason; !strings.Contains(reason, "switched in") {
		t.Errorf("reason = %q", reason)
	}
}

// TestBuild_BaselineThatRunsOutOfTime_NoVerdict has tests that end as a run
// stopped for a loop does, with no mutant on: nothing is run against them.
func TestBuild_BaselineThatRunsOutOfTime_NoVerdict(t *testing.T) {
	t.Parallel()

	test := `package m

import (
	"fmt"
	"os"
	"testing"
)

func TestLoops(t *testing.T) {
	Less(1, 2)
	fmt.Println(` + strconv.Quote(schemata.LoopMessage) + `)
	os.Exit(` + strconv.Itoa(schemata.LoopExitCode) + `)
}
`

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": test}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")
	e := engineFor(t, bc, ModeSchemata)

	got := runBuilt(t, e, mutants[i:i+1])

	stats := e.Stats()
	if got.Status != mutation.StatusError || stats.Builds != 1 || stats.BaselineFailures != 1 ||
		stats.Phases[PhaseMutants].Processes != 0 {
		t.Errorf("%s; built %d times, %d baseline failures, %d mutant runs; want an error and nothing run",
			got.Status, stats.Builds, stats.BaselineFailures, stats.Phases[PhaseMutants].Processes)
	}

	noStageLeft(t, e)
}

func TestBuild_PackageWithoutTests_SurvivesUnrun(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")
	e := engineFor(t, bc, ModeSchemata)

	got := runBuilt(t, e, mutants[i:i+1])

	stats := e.Stats()
	if got.Status != mutation.StatusSurvived || got.Output != "no test files" || stats.Overlaid != 0 {
		t.Errorf("%s %q, %d on their own; want a survivor for want of tests", got.Status, got.Output, stats.Overlaid)
	}
}

func TestBuild_PackageThatCannotBeRewritten_BuiltOnItsOwn(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{
		"a.go":      valuesSrc,
		"a_test.go": "package m\n\nimport \"testing\"\n\nfunc TestLess(t *testing.T) {\n\tif Less(2, 2) {\n\t\tt.Fatal()\n\t}\n}\n",
		// The runtime package would have to be written where this is.
		"internal/gomurt/gomurt.go": "package gomurt\n",
	}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")
	e := engineFor(t, bc, ModeSchemata)

	got := runBuilt(t, e, mutants[i:i+1])

	if stats := e.Stats(); got.Status != mutation.StatusKilled || stats.Overlaid != 1 || stats.Builds != 0 {
		t.Errorf("%s (%s); built %d times, %d on their own; want killed on its own", got.Status, got.Error,
			stats.Builds, stats.Overlaid)
	}
}

// pickOne returns the first mutant of the function name.
func pickOne(t *testing.T, mutants []mutation.Mutant, name string) mutation.Mutant {
	t.Helper()

	for _, m := range mutants {
		if m.Function == name {
			return m
		}
	}

	t.Fatalf("no mutant of %s", name)

	return mutation.Mutant{}
}

// buildNow builds the one package of mutants as build finds it once the compile
// checks are over, which said of each what verdicts says, and runs what that
// queues.
func buildNow(e *Engine, mutants []mutation.Mutant, verdicts []compilecheck.Verdict, done ...int) []mutation.Result {
	r := &run{
		e: e, ctx: context.Background(), timeout: 60, workers: 2, mutants: mutants,
		results: make([]mutation.Result, len(mutants)), sched: newScheduler(), selecting: true,
	}

	g := r.groups()[0]
	g.verdicts = make([]compilecheck.Result, len(verdicts))

	for k, v := range verdicts {
		g.verdicts[k].Verdict = v
	}

	for _, k := range done {
		g.done[k] = true
	}

	r.build(g)
	r.sched.run(1)

	return r.results
}

// TestBuild_NothingLeftToRun_TestsNotNotedToPass checks a package whose every
// mutant was decided by its compile check: its tests never ran.
func TestBuild_NothingLeftToRun_TestsNotNotedToPass(t *testing.T) {
	t.Parallel()

	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = e.Close() })

	dir := t.TempDir()
	buildNow(e, []mutation.Mutant{{FilePath: filepath.Join(dir, "a.go")}}, []compilecheck.Verdict{compilecheck.Fails}, 0)

	if len(e.checked) != 0 {
		t.Errorf("checked = %v, want no package noted", e.checked)
	}
}

// TestBuild_MutantThatCannotBeSwitched_PackageRunsItsTests checks that killers
// stand for the tests of a package only where each mutant of it is switched.
func TestBuild_MutantThatCannotBeSwitched_PackageRunsItsTests(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		functions []string
		verdicts  []compilecheck.Verdict
	}{
		"beside one that is switched": {
			functions: []string{"Add", "Sub"},
			verdicts:  []compilecheck.Verdict{compilecheck.Compiles, compilecheck.Unknown},
		},
		"alone": {functions: []string{"Add"}, verdicts: []compilecheck.Verdict{compilecheck.Unknown}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			bc, all, _ := aloneModule(t, "")

			var mutants []mutation.Mutant
			for _, function := range tt.functions {
				mutants = append(mutants, pickOne(t, all, function))
			}

			e := engineFor(t, bc, ModeSchemata)
			e.SetWarnWriter(io.Discard)
			e.SetPriorKillers(killersBy(mutants, aloneKillers))
			e.SetBaselineOptional([]string{filepath.Dir(mutants[0].FilePath)})

			for _, got := range buildNow(e, mutants, tt.verdicts) {
				if got.Status != mutation.StatusKilled {
					t.Errorf("%s: %s (%s), want every mutant run and killed", got.Mutant.Function, got.Status, got.Error)
				}
			}

			if n := e.Stats().Overlaid; n != 1 {
				t.Errorf("%d built on their own, want 1", n)
			}
		})
	}
}

// TestBuild_KillersDecideAll_PackageCountsAsPassing checks what is left when
// nothing else of a package runs.
func TestBuild_KillersDecideAll_PackageCountsAsPassing(t *testing.T) {
	t.Parallel()

	bc, all, _ := aloneModule(t, "")
	mutants := []mutation.Mutant{pickOne(t, all, "Add")}

	results, e := aloneRun(t, bc, mutants, killersBy(mutants, aloneKillers))

	wantKilledBy(t, results, aloneKillers)

	if n := e.Stats().Phases[PhaseBaseline].Processes; n != 0 {
		t.Errorf("%d baseline runs, want none", n)
	}

	if failure, noted := e.checked[filepath.Dir(mutants[0].FilePath)]; !noted || failure != nil {
		t.Errorf("checked = %v, want the package noted to pass", e.checked)
	}

	noStageLeft(t, e)
}
