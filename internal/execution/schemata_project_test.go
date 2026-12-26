package execution

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/execution/internal/verdicts"
	"github.com/sivchari/gomu/internal/mutation"
)

// firstReason returns the reason of the first fallback, for failure messages.
func firstReason(fallbacks []Fallback) string {
	if len(fallbacks) == 0 {
		return "(none recorded)"
	}

	return fallbacks[0].Reason
}

// TestSchemata_RunsMutantsOfAnOldModuleInOneBuild is the regression test for a
// run that built every mutant on its own for any module whose go directive is
// older than go1.18, which includes much of the library code in use: the
// packages must be built once, with the mutants switched at run time, and
// every mutant that is not must say why.
func TestSchemata_RunsMutantsOfAnOldModuleInOneBuild(t *testing.T) {
	t.Parallel()

	c := testdata.OldModule(t)
	mutants := c.Mutants
	want := c.Verdicts(t)
	results, e := runSchemata(t, c)

	stats := e.Stats()

	if stats.Builds != 1 || stats.BuildFailures != 0 {
		t.Errorf("builds = %d, build failures = %d, want one build of the package", stats.Builds, stats.BuildFailures)
	}

	if stats.Switched == 0 {
		t.Fatalf("no mutant was switched at run time: %d mutants built on their own, the first because: %s", stats.Overlaid, firstReason(stats.Fallbacks))
	}

	if len(stats.Fallbacks) != stats.Overlaid {
		t.Errorf("%d mutants were built on their own but %d say why", stats.Overlaid, len(stats.Fallbacks))
	}

	for _, f := range stats.Fallbacks {
		if strings.TrimSpace(f.Reason) == "" {
			t.Errorf("%s:%d:%d (%s) was built on its own without a reason", filepath.Base(f.Mutant.FilePath), f.Mutant.Line, f.Mutant.Column, f.Mutant.Type)
		}
	}

	killed := 0

	for _, r := range results {
		if r.Status == mutation.StatusKilled {
			killed++
		}

		if r.Status == mutation.StatusError {
			t.Errorf("%s:%d: error %q\n%s", filepath.Base(r.Mutant.FilePath), r.Mutant.Line, r.Error, r.Output)
		}
	}

	if killed == 0 {
		t.Error("the tests kill no mutant")
	}

	// The overlay engine must agree on every mutant, which TestOverlay_OldModule
	// of the package overlayverdicts checks against the same file.
	for i, m := range mutants {
		if results[i].Status != want[i] {
			t.Errorf("%d:%d %s: schemata %s (%s), overlay %s", m.Line, m.Column, m.Description, results[i].Status, results[i].Engine, want[i])
		}
	}
}

// TestSchemata_SaysWhyAPackageIsBuiltOnItsOwn checks that a package that
// cannot be rewritten does not slow the run down silently: every one of its
// mutants carries the reason.
func TestSchemata_SaysWhyAPackageIsBuiltOnItsOwn(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	files := maps.Clone(verdicts.ProjectFiles)

	// The runtime package would have to be written where this exists.
	files["internal/gomurt/gomurt.go"] = "package gomurt\n"

	dir := verdicts.NewProject(t, files)

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	// A few mutants show that each carries the reason; each is built on its own,
	// and their verdicts are not looked at.
	mutants := verdicts.MutantsOf(t, bc, filepath.Join(dir, "calc.go"))[:4]

	e, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	e.SetBuildContext(bc)

	if _, err := e.RunAll(context.Background(), mutants, 2, 60, nil); err != nil {
		t.Fatalf("RunAll: %v", err)
	}

	stats := e.Stats()

	if stats.Switched != 0 || stats.Builds != 0 {
		t.Errorf("a package that cannot be rewritten was built %d times, %d mutants switched", stats.Builds, stats.Switched)
	}

	viable := stats.Overlaid
	if viable == 0 || len(stats.Fallbacks) != viable {
		t.Fatalf("%d mutants ran on their own, %d reasons", viable, len(stats.Fallbacks))
	}

	for _, f := range stats.Fallbacks {
		if !strings.Contains(f.Reason, "cannot be rewritten") || !strings.Contains(f.Reason, "exists") {
			t.Errorf("reason %q does not say why the package was not rewritten", f.Reason)
		}
	}
}

// TestSchemata_SaysWhyTheRunIsBuiltOnItsOwn checks the reason for a run that
// cannot use the engine at all.
func TestSchemata_SaysWhyTheRunIsBuiltOnItsOwn(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := verdicts.NewProject(t, verdicts.ProjectFiles)

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	mutants := verdicts.MutantsOf(t, bc, filepath.Join(dir, "calc.go"))[:2]

	e, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	e.SetBuildContext(bc)
	e.SetTestArgs([]string{"-json"})

	if _, err := e.RunAll(context.Background(), mutants, 2, 60, nil); err != nil {
		t.Fatalf("RunAll: %v", err)
	}

	stats := e.Stats()
	if len(stats.Fallbacks) != len(mutants) || !strings.Contains(stats.Fallbacks[0].Reason, "test flag") {
		t.Errorf("every mutant must say that a test flag rules out the engine, the first says: %s", firstReason(stats.Fallbacks))
	}
}
