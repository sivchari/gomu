package execution

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/compilecheck"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/timing"
)

// The tests in this file build a package for real, one as small as will do:
// what run.build decides cannot be reached without a test binary of it.

// runBuilt runs one mutant with two workers.
// It stops a run that builds the package again, or keeps
// running its baseline, since such a run would never end.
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
				if s := e.Stats(); s.Builds > 1 || s.Phases[PhaseBaseline].Processes > 20 {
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

func TestRunOriginal_ReportsTheTestProcessDuration(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")
	e := engineFor(t, bc, ModeOverlay, "-short")
	trace := timing.New()
	e.SetTiming(trace)

	r := &run{e: e, ctx: t.Context(), timeout: 60, mutants: mutants}
	g := r.groups()[0]
	base, _ := r.runOriginal(g, t.TempDir())

	if base.Status != mutation.StatusSurvived {
		t.Fatalf("baseline: %s (%s)\n%s", base.Status, base.Error, base.Output)
	}

	var report strings.Builder

	trace.Write(&report, 1)

	for line := range strings.SplitSeq(report.String(), "\n") {
		times, ok := strings.CutPrefix(strings.TrimSpace(line), "original baseline")
		if !ok {
			continue
		}

		fields := strings.Fields(times)

		executed, err := time.ParseDuration(fields[len(fields)-1])
		if err != nil {
			t.Fatal(err)
		}

		// Each trace duration is rounded to the nearest tenth of a second.
		if got := time.Duration(base.ExecutionTime) * time.Millisecond; got > executed+50*time.Millisecond {
			t.Errorf("baseline took %s, but its test process took at most %s\n%s", got, executed+50*time.Millisecond, report.String())
		}

		return
	}

	t.Fatalf("missing original baseline timing in:\n%s", report.String())
}

func TestRunOriginal_ReportsZeroDurationWithoutTestFiles(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc}, "a.go")
	e := engineFor(t, bc, ModeOverlay)
	r := &run{e: e, ctx: t.Context(), timeout: 60, mutants: mutants}
	g := r.groups()[0]

	base, original := r.runOriginal(g, t.TempDir())
	if base.Status != mutation.StatusSurvived || original.bin != "" || base.ExecutionTime != 0 {
		t.Errorf("baseline status %s, binary %q, execution time %dms; want SURVIVED with no binary and zero execution time (%s)",
			base.Status, original.bin, base.ExecutionTime, base.Error)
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
	if got.Status != mutation.StatusKilled || stats.Overlaid != 1 || stats.Builds != 1 {
		t.Fatalf("%s (%s); built %d times, %d on their own; want killed on its own after one build of all",
			got.Status, got.Error, stats.Builds, stats.Overlaid)
	}

	if reason := stats.Fallbacks[0].Reason; !strings.Contains(reason, "switched in") {
		t.Errorf("reason = %q", reason)
	}
}

// TestBuild_BaselineThatRunsOutOfTime_NoVerdict verifies that a timeout without
// a mutant produces no mutant verdict.
func TestBuild_BaselineThatRunsOutOfTime_NoVerdict(t *testing.T) {
	t.Parallel()

	test := `package m

import "testing"

func TestLoops(t *testing.T) {
	Less(1, 2)
	panic("test timed out after 1m0s")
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

// buildNow builds the one package of mutants as build finds it once the compile
// checks are over, which said of each what verdicts says, and runs what that
// queues.
func buildNow(e *Engine, mutants []mutation.Mutant, verdicts []compilecheck.Verdict, done ...int) []mutation.Result {
	r := &run{
		e: e, ctx: context.Background(), timeout: 60, mutants: mutants,
		results: make([]mutation.Result, len(mutants)), sched: newScheduler(), recording: true,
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
