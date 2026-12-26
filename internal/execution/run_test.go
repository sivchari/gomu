package execution

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// module writes files as a module in a temporary directory and returns its
// build context and the mutants of the files named mutate.
func module(t *testing.T, files map[string]string, mutate ...string) (*analysis.BuildContext, []mutation.Mutant) {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := t.TempDir()

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	files["go.mod"] = "module example.com/m\n\ngo 1.22\n"

	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	gen, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	gen.SetBuildContext(bc)

	var mutants []mutation.Mutant

	for _, name := range mutate {
		generated, err := gen.GenerateMutants(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}

		mutants = append(mutants, generated...)
	}

	return bc, mutants
}

// engineFor returns an engine for bc, closed when the test ends.
func engineFor(t *testing.T, bc *analysis.BuildContext, mode Mode, testArgs ...string) *Engine {
	t.Helper()

	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { e.Close() })

	e.SetBuildContext(bc)
	e.SetMode(mode)
	e.SetTestArgs(testArgs)

	return e
}

const addSrc = `package m

func Add(a, b int) int { return a + b }

func Sub(a, b int) int { return a - b }
`

const addTest = `package m

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("Add")
	}
}

func TestSub(t *testing.T) {
	if Sub(3, 1) != 2 {
		t.Fatal("Sub")
	}
}

func TestAlwaysFails(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}

	t.Fatal("always")
}
`

func TestParseMode(t *testing.T) {
	for name, want := range map[string]Mode{"": ModeSchemata, "schemata": ModeSchemata, "overlay": ModeOverlay} {
		if got, err := ParseMode(name); err != nil || got != want {
			t.Errorf("ParseMode(%q) = %q, %v; want %q", name, got, err, want)
		}
	}

	if _, err := ParseMode("fast"); err == nil {
		t.Error("an unknown engine must be rejected")
	}
}

// testFlagRuns are flags after -- that select tests, each with the verdicts it
// must lead to.
var testFlagRuns = []struct {
	name string
	// verdicts names the file of the overlay engine's verdicts.
	verdicts string
	args     []string
	// want is the status of every mutant of Add.
	want mutation.Status
}{
	{
		name:     "-run selects the tests",
		verdicts: "testflags_run",
		args:     []string{"-run", "^TestAdd$"},
		want:     mutation.StatusKilled,
	},
	{
		name:     "-short skips the failing test",
		verdicts: "testflags_short",
		args:     []string{"-short", "-count=1"},
		want:     mutation.StatusKilled,
	},
	{
		name:     "no test runs, so nothing was tested",
		verdicts: "testflags_none",
		args:     []string{"-run", "^TestNothing$"},
		want:     mutation.StatusError,
	},
}

// testFlagRun returns the mutants of addSrc to run with args.
func testFlagRun(t *testing.T, name string, args []string) comparedRun {
	t.Helper()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")

	return comparedRun{
		name:     name,
		dir:      filepath.Dir(mutants[0].FilePath),
		bc:       bc,
		mutants:  mutants,
		testArgs: args,
		workers:  4,
		timeout:  60,
	}
}

func TestOverlay_TestFlags(t *testing.T) {
	t.Parallel()

	for _, tt := range testFlagRuns {
		t.Run(tt.name, func(t *testing.T) {
			c := testFlagRun(t, tt.verdicts, tt.args)
			// Where no test runs, an error is the verdict.
			c.errorIsVerdict = tt.want == mutation.StatusError

			checkOverlay(t, c)
		})
	}
}

// TestRunAll_TestFlagsReachTheTestBinary checks that flags after -- select
// tests when the test binary is run directly, as go test would.
func TestRunAll_TestFlagsReachTheTestBinary(t *testing.T) {
	t.Parallel()

	for _, tt := range testFlagRuns {
		t.Run(tt.name, func(t *testing.T) {
			c := testFlagRun(t, tt.verdicts, tt.args)
			mutants := c.mutants
			want := c.verdicts(t)
			got := c.run(t, c.engine(t, ModeSchemata))

			switched := 0

			for i, m := range mutants {
				if got[i].Engine == string(ModeSchemata) {
					switched++

					if got[i].Status != want[i] {
						t.Errorf("%s: schemata %s, overlay %s\n%s", m.Description, got[i].Status, want[i], got[i].Output)
					}
				}

				if m.Line == 3 && m.Type == "arithmetic_binary" && got[i].Status != tt.want {
					t.Errorf("%s: %s, want %s\n%s", m.Description, got[i].Status, tt.want, got[i].Output)
				}
			}

			if switched == 0 {
				t.Error("nothing was switched at run time")
			}
		})
	}
}

// TestRunAll_BaselineFailureIsNotAKill checks that tests that fail on the
// original code kill nothing, whichever engine runs them: the package's
// mutants are errors.
func TestRunAll_BaselineFailureIsNotAKill(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			e := engineFor(t, bc, mode) // TestAlwaysFails runs

			results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			errors := 0

			for i, r := range results {
				switch r.Status {
				case mutation.StatusKilled, mutation.StatusSurvived:
					t.Errorf("%s: %s, want ERROR or NOT_VIABLE", mutants[i].Description, r.Status)
				case mutation.StatusError:
					errors++

					if !strings.Contains(r.Error, "do not pass without any mutation") {
						t.Errorf("%s: error %q", mutants[i].Description, r.Error)
					}
				}
			}

			if errors == 0 {
				t.Error("no mutant was reported as an error")
			}

			if e.Stats().BaselineFailures != 1 {
				t.Errorf("stats = %+v", e.Stats())
			}

			if e.Stats().Overlaid != 0 {
				t.Errorf("no mutant may run after a failed baseline: %+v", e.Stats())
			}
		})
	}
}

func TestMutantLimit(t *testing.T) {
	for _, tt := range []struct{ base, configured, want time.Duration }{
		{50 * time.Millisecond, 30 * time.Second, 2 * time.Second},
		{time.Second, 30 * time.Second, 10 * time.Second},
		{10 * time.Second, 30 * time.Second, 30 * time.Second},
		{50 * time.Millisecond, time.Second, time.Second},
		{time.Second, 0, 10 * time.Second},
	} {
		if got := mutantLimit(tt.base, tt.configured); got != tt.want {
			t.Errorf("mutantLimit(%v, %v) = %v, want %v", tt.base, tt.configured, got, tt.want)
		}
	}
}

func TestRunAll_OverlayModeBuildsEveryMutantItself(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")

	e := engineFor(t, bc, ModeOverlay, "-short")

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	stats := e.Stats()
	if stats.Builds != 0 || stats.Switched != 0 || stats.Overlaid != len(mutants) {
		t.Errorf("stats = %+v, want %d overlay builds and nothing else", stats, len(mutants))
	}

	for i, r := range results {
		if r.Engine != string(ModeOverlay) {
			t.Errorf("mutant %d ran through %q", i, r.Engine)
		}
	}
}

func TestRunAll_UntranslatableTestFlagsUseTheOverlay(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")

	e := engineFor(t, bc, ModeSchemata, "-short", "-json")

	results, err := e.RunAll(context.Background(), mutants[:2], 2, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i, r := range results {
		if r.Engine != string(ModeOverlay) {
			t.Errorf("mutant %d ran through %q; -json cannot reach a test binary", i, r.Engine)
		}
	}

	if e.Stats().Builds != 0 {
		t.Error("no package may be built for the schemata engine")
	}
}

func TestRunAll_ReportsEachResultOnce(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")

	seen := make([]int, len(mutants))

	e := engineFor(t, bc, ModeSchemata, "-short")

	results, err := e.RunAll(context.Background(), mutants, 3, 60, func(i int, r mutation.Result) {
		seen[i]++

		if r.Mutant.ID != mutants[i].ID {
			t.Errorf("result %d belongs to %s", i, r.Mutant.ID)
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	for i, n := range seen {
		if n != 1 {
			t.Errorf("mutant %d reported %d times", i, n)
		}

		if results[i].Mutant.ID != mutants[i].ID {
			t.Errorf("results[%d] is %s", i, results[i].Mutant.ID)
		}
	}
}

func TestRunAll_VerifyComparesWithTheOverlay(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")

	t.Run("agreement", func(t *testing.T) {
		var warnings bytes.Buffer

		e := engineFor(t, bc, ModeSchemata, "-short")
		e.SetVerify(3)
		e.SetWarnWriter(&warnings)

		if _, err := e.RunAll(context.Background(), mutants, 4, 60, nil); err != nil {
			t.Fatal(err)
		}

		if stats := e.Stats(); stats.Verified != 3 || stats.Mismatches != 0 {
			t.Errorf("stats = %+v, want 3 verified and no mismatch", stats)
		}

		if warnings.Len() != 0 {
			t.Errorf("unexpected warning: %s", warnings.String())
		}
	})

	t.Run("disagreement keeps the overlay's result", func(t *testing.T) {
		var warnings bytes.Buffer

		e := engineFor(t, bc, ModeSchemata, "-short")
		e.SetVerify(1000)
		e.SetWarnWriter(&warnings)

		// Pretend that the overlay saw every mutant survive.
		e.overlayRun = func(_ context.Context, m mutation.Mutant, _ time.Duration) mutation.Result {
			return mutation.Result{Mutant: m, Status: mutation.StatusSurvived, Engine: string(ModeOverlay)}
		}

		results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
		if err != nil {
			t.Fatal(err)
		}

		stats := e.Stats()
		if stats.Verified != stats.Switched || stats.Mismatches == 0 {
			t.Errorf("stats = %+v", stats)
		}

		if !strings.Contains(warnings.String(), "schemata and overlay disagree") {
			t.Errorf("no warning was written: %q", warnings.String())
		}

		for i, r := range results {
			if r.Status == mutation.StatusKilled {
				t.Errorf("mutant %d: the overlay's result must replace the schemata's, got %s", i, r.Status)
			}
		}
	})
}

// TestRunAll_CancelledRunStopsTheChecksAndLeaksNothing verifies that a run
// whose context has ended returns, reports every mutant as not executed, and
// leaves no check goroutine behind.
func TestRunAll_CancelledRunStopsTheChecksAndLeaksNothing(t *testing.T) {
	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")
	e := engineFor(t, bc, ModeSchemata, "-short")

	before := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	results, err := e.RunAll(ctx, mutants, 1, 60, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunAll error = %v, want context.Canceled", err)
	}

	if len(results) != len(mutants) {
		t.Fatalf("%d results for %d mutants", len(results), len(mutants))
	}

	for i, r := range results {
		if r.Status != mutation.StatusError {
			t.Errorf("mutant %d: status %s, want %s", i, r.Status, mutation.StatusError)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines after the run, %d before", after, before)
	}
}
