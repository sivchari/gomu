package execution

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// projectFiles is a package shaped like a real project's: a module whose go
// directive predates generics, a build constraint in the old and the new form,
// a file the run does not mutate, and two test files, one of them external.
var projectFiles = map[string]string{
	"go.mod": "module example.com/old\n\ngo 1.12\n",
	"calc.go": `//go:build !ignore_me
// +build !ignore_me

// Package old is a library that has not moved its go directive since 2019.
package old

import "errors"

// Sum adds up the values.
func Sum(values ...int) int {
	total := 0

	for i := 0; i < len(values); i++ {
		total += values[i]
	}

	return total
}

// Div divides a by b.
func Div(a, b int) (int, error) {
	if b == 0 {
		return 0, errors.New("division by zero")
	}

	return a / b, nil
}
`,
	"other.go": `package old

// Name is in the package but is not what the run mutates.
func Name() string { return "old" }
`,
	"calc_test.go": `package old

import "testing"

func TestSum(t *testing.T) {
	if got := Sum(1, 2, 3); got != 6 {
		t.Fatalf("Sum = %d, want 6", got)
	}
}
`,
	"div_test.go": `package old

import "testing"

func TestDiv(t *testing.T) {
	if got, err := Div(6, 3); err != nil || got != 2 {
		t.Fatalf("Div = %d, %v", got, err)
	}

	if _, err := Div(1, 0); err == nil {
		t.Fatal("Div by zero must fail")
	}
}
`,
	"ext_test.go": `package old_test

import (
	"testing"

	"example.com/old"
)

func TestName(t *testing.T) {
	if old.Name() != "old" {
		t.Fatal("wrong name")
	}
}
`,
}

// newProject writes files into a fresh directory, whose symlinks are resolved
// the way the go tool reports paths, and returns it.
func newProject(t *testing.T, files map[string]string) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range files {
		path := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// firstReason returns the reason of the first fallback, for failure messages.
func firstReason(fallbacks []Fallback) string {
	if len(fallbacks) == 0 {
		return "(none recorded)"
	}

	return fallbacks[0].Reason
}

// mutantsOf generates the mutants of one file only, as a .gomuignore that
// lets a single file through does.
func mutantsOf(t *testing.T, bc *analysis.BuildContext, path string) []mutation.Mutant {
	t.Helper()

	gen, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	gen.SetBuildContext(bc)

	mutants, err := gen.GenerateMutants(path)
	if err != nil {
		t.Fatalf("GenerateMutants(%s): %v", path, err)
	}

	return mutants
}

// oldModuleRun returns the mutants of calc.go in a fresh copy of projectFiles.
func oldModuleRun(t *testing.T) comparedRun {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := newProject(t, projectFiles)

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	mutants := mutantsOf(t, bc, filepath.Join(dir, "calc.go"))
	if len(mutants) == 0 {
		t.Fatal("calc.go produced no mutants")
	}

	return comparedRun{name: "oldmodule", dir: dir, bc: bc, mutants: mutants, workers: 2, timeout: 60}
}

func TestOverlay_OldModule(t *testing.T) {
	t.Parallel()

	checkOverlay(t, oldModuleRun(t))
}

// TestSchemata_RunsMutantsOfAnOldModuleInOneBuild is the regression test for a
// run that built every mutant on its own for any module whose go directive is
// older than go1.18, which includes much of the library code in use: the
// packages must be built once, with the mutants switched at run time, and
// every mutant that is not must say why.
func TestSchemata_RunsMutantsOfAnOldModuleInOneBuild(t *testing.T) {
	t.Parallel()

	c := oldModuleRun(t)
	mutants := c.mutants
	want := c.verdicts(t)

	e := c.engine(t, ModeSchemata)
	results := c.run(t, e)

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
	// checks against the same file.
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

	files := maps.Clone(projectFiles)

	// The runtime package would have to be written where this exists.
	files["internal/gomurt/gomurt.go"] = "package gomurt\n"

	dir := newProject(t, files)

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	// A few mutants show that each carries the reason; each is built on its own,
	// and their verdicts are not looked at.
	mutants := mutantsOf(t, bc, filepath.Join(dir, "calc.go"))[:4]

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

	dir := newProject(t, projectFiles)

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	mutants := mutantsOf(t, bc, filepath.Join(dir, "calc.go"))[:2]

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
