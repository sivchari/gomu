package gomu

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

const (
	reuseModule = "module example.com/proj\n\ngo 1.22\n"

	libSource = `package lib

func Add(a, b int) int {
	return a + b
}
`

	libTest = `package lib

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("Add(2, 3)")
	}
}
`

	appSource = `package app

import "example.com/proj/lib"

func Sum3(a, b, c int) int {
	if a < 0 {
		return 0
	}

	return lib.Add(lib.Add(a, b), c)
}
`

	appTest = `package app

import "testing"

func TestSum3(t *testing.T) {
	if Sum3(1, 2, 3) != 6 {
		t.Fatal("Sum3(1, 2, 3)")
	}
}
`

	otherSource = `package other

func Neg(x int) int {
	return -x
}
`

	otherTest = `package other

import "testing"

func TestNeg(t *testing.T) {
	if Neg(4) != -4 {
		t.Fatal("Neg(4)")
	}
}
`
)

// reuseProject writes a module of three packages: app depends on lib, and
// other is unrelated. Every package has a test.
func reuseProject(t *testing.T) string {
	t.Helper()

	root := appProject(t)
	writeProjectFile(t, root, "other/other.go", otherSource)
	writeProjectFile(t, root, "other/other_test.go", otherTest)

	return root
}

// appProject is libProject with app, which depends on lib.
func appProject(t *testing.T) string {
	t.Helper()

	root := libProject(t)
	writeProjectFile(t, root, "app/app.go", appSource)
	writeProjectFile(t, root, "app/app_test.go", appTest)

	return root
}

// libProject writes a module of one package, lib, with a test.
func libProject(t *testing.T) string {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	writeProjectFile(t, root, "go.mod", reuseModule)
	writeProjectFile(t, root, "lib/lib.go", libSource)
	writeProjectFile(t, root, "lib/lib_test.go", libTest)

	return root
}

func writeProjectFile(t *testing.T, root, name, content string) {
	t.Helper()

	path := filepath.Join(root, name)

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	writeFile(t, path, content)
}

// reuseRun is the outcome of one run of gomu.
type reuseRun struct {
	summary *report.Summary
	engine  *Engine
	output  string
	err     error
}

// executed is how many mutants the run started a test process or build for.
func (r reuseRun) executed() int {
	stats := r.engine.executor.Stats()

	return stats.Switched + stats.Overlaid
}

// reusedIn counts the results of files under dir that were reused, and all
// results of those files.
func (r reuseRun) reusedIn(dir string) (reused, total int) {
	for _, res := range r.summary.Results {
		if !strings.Contains(filepath.ToSlash(res.Mutant.FilePath), "/"+dir+"/") {
			continue
		}

		total++

		if res.Reused {
			reused++
		}
	}

	return reused, total
}

// runProject runs gomu on every file of project. before may adjust the engine
// before it runs.
func runProject(t *testing.T, project string, opts *RunOptions) reuseRun {
	t.Helper()

	return runProjectContext(t.Context(), t, project, opts, nil)
}

// runProjectContext is runProject with a context to cancel the run, and a
// function that may adjust the engine before it runs.
func runProjectContext(ctx context.Context, t *testing.T, project string, opts *RunOptions, before func(*Engine)) reuseRun {
	t.Helper()

	t.Chdir(t.TempDir())

	if opts.Workers == 0 {
		opts.Workers = 2
	}

	opts.Timeout = 60
	opts.Output = "json"

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}

	if before != nil {
		before(engine)
	}

	run := reuseRun{engine: engine}

	run.output = captureStdout(t, func() { run.err = engine.Run(ctx, project+"/...", opts) })

	data, readErr := os.ReadFile("mutation-report.json")
	if readErr != nil {
		if run.err == nil {
			t.Fatalf("no report: %v\n%s", readErr, run.output)
		}

		return run
	}

	run.summary = new(report.Summary)

	if err := json.Unmarshal(data, run.summary); err != nil {
		t.Fatal(err)
	}

	return run
}

// planProject returns what a run of every file of project would take over from
// the stored results, without running anything: in its results, a mutant that
// would run is not marked as reused.
//
// The options are those of runProject, as stored verdicts hold only for them.
// A test that uses it has to see something reused in one of its cases, or a
// difference in options would pass for "everything runs again".
func planProject(t *testing.T, project string) reuseRun {
	t.Helper()

	t.Chdir(t.TempDir())

	opts := &RunOptions{Workers: 2, Timeout: 60, Output: "json"}

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = engine.executor.Close() })

	target, err := engine.resolveTarget([]string{project + "/..."}, opts)
	if err != nil {
		t.Fatal(err)
	}

	root := moduleRoot(target)
	engine.mutator.SetRoot(root)

	_, files, _, err := engine.discover(target, opts, nil)
	if err != nil {
		t.Fatal(err)
	}

	engine.openStore(root)

	perFile := make([][]mutation.Mutant, len(files))

	for i, file := range files {
		generation, _, err := engine.generateSelected(file, nil)
		if err != nil {
			t.Fatal(err)
		}

		perFile[i] = generation.Mutants
	}

	mutants, _, _ := gather(files, perFile, dirSet{})
	plan := engine.planReuse(mutants, opts, scopeDir(target), root)

	return reuseRun{engine: engine, summary: &report.Summary{Results: plan.results}}
}

func statuses(results []mutation.Result) map[string]mutation.Status {
	out := make(map[string]mutation.Status, len(results))
	for _, r := range results {
		out[r.Mutant.ID] = r.Status
	}

	return out
}

func requireOK(t *testing.T, r reuseRun) {
	t.Helper()

	if r.err != nil {
		t.Fatalf("Run: %v\n%s", r.err, r.output)
	}

	if len(r.summary.Results) == 0 {
		t.Fatalf("no results\n%s", r.output)
	}
}

// TestRun_ReuseAcrossPackages runs the three packages once and checks what a
// later run takes over from that one, each case on a copy of its own.
func TestRun_ReuseAcrossPackages(t *testing.T) {
	base := reuseProject(t)

	first := runProject(t, base, &RunOptions{})
	requireOK(t, first)

	if _, err := os.Stat(filepath.Join(base, ".gomu", "results.json")); err != nil {
		t.Errorf("results were not stored in the module: %v", err)
	}

	for _, tc := range []struct {
		name  string
		check func(t *testing.T, project string, first reuseRun)
	}{
		{"nothing changed runs nothing", checkNothingChangedRunsNothing},
		{"a change in a dependency reruns the dependent", checkDependencyChange},
		{"a change in a test file reruns the package", checkTestFileChange},
		{"a change in an unrelated package keeps the others", checkUnrelatedChange},
		{"fresh reruns everything", checkFreshRerunsEverything},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, copyProject(t, base), first)
		})
	}
}

// checkNothingChangedRunsNothing checks that a second run reports the same
// statuses, all marked as reused, without running a mutant.
func checkNothingChangedRunsNothing(t *testing.T, project string, first reuseRun) {
	t.Helper()

	if first.executed() == 0 {
		t.Fatal("the first run executed nothing")
	}

	for _, res := range first.summary.Results {
		if res.Reused {
			t.Errorf("%s is reused in the first run", res.Mutant.ID)
		}
	}

	second := runProject(t, project, &RunOptions{})
	requireOK(t, second)

	if n := second.executed(); n != 0 {
		t.Errorf("the second run executed %d mutants, want 0", n)
	}

	if n := second.engine.executor.Stats().Builds; n != 0 {
		t.Errorf("the second run built %d test binaries, want 0", n)
	}

	want, got := statuses(first.summary.Results), statuses(second.summary.Results)
	if len(got) != len(want) {
		t.Fatalf("second run has %d results, first has %d", len(got), len(want))
	}

	for id, status := range want {
		if got[id] != status {
			t.Errorf("mutant %s: %s in the second run, %s in the first", id, got[id], status)
		}
	}

	for _, res := range second.summary.Results {
		if !res.Reused {
			t.Errorf("mutant %s was not marked as reused", res.Mutant.ID)
		}
	}

	if second.summary.Statistics.Score != first.summary.Statistics.Score {
		t.Errorf("score %.1f, was %.1f", second.summary.Statistics.Score, first.summary.Statistics.Score)
	}

	if !strings.Contains(second.output, "Reused") || !strings.Contains(second.output, "--fresh") {
		t.Errorf("the output does not say that results were reused:\n%s", second.output)
	}

	if _, err := os.Stat(filepath.Join(project, ".gomu_history.json")); err == nil {
		t.Error("the old history file was written")
	}
}

// checkDependencyChange checks that editing a package invalidates the packages
// built with it, and only those.
func checkDependencyChange(t *testing.T, project string, _ reuseRun) {
	t.Helper()

	writeProjectFile(t, project, "lib/lib.go", strings.Replace(libSource, "a + b", "b + a", 1))

	second := runProject(t, project, &RunOptions{})
	requireOK(t, second)

	for dir, wantReused := range map[string]bool{"lib": false, "app": false, "other": true} {
		reused, total := second.reusedIn(dir)
		if total == 0 {
			t.Fatalf("%s has no results", dir)
		}

		if (reused == total) != wantReused || (!wantReused && reused != 0) {
			t.Errorf("%s: %d of %d results reused, want reused = %v", dir, reused, total, wantReused)
		}
	}
}

// checkTestFileChange checks that a test file is an input of its package, and
// of no other.
func checkTestFileChange(t *testing.T, project string, _ reuseRun) {
	t.Helper()

	writeProjectFile(t, project, "lib/lib_test.go", strings.Replace(libTest, "Add(2, 3) != 5", "Add(3, 2) != 5", 1))

	second := planProject(t, project)
	requireOK(t, second)

	for dir, wantReused := range map[string]bool{"lib": false, "app": true, "other": true} {
		reused, total := second.reusedIn(dir)
		if total == 0 {
			t.Fatalf("%s has no results", dir)
		}

		// A mutant that does not compile does not depend on the tests, so a
		// package that reruns may still reuse that verdict.
		if (reused == total) != wantReused {
			t.Errorf("%s: %d of %d results reused, want reused = %v", dir, reused, total, wantReused)
		}
	}
}

// checkUnrelatedChange checks that a package that nothing depends on can change
// without invalidating the rest.
func checkUnrelatedChange(t *testing.T, project string, _ reuseRun) {
	t.Helper()

	writeProjectFile(t, project, "other/other.go", strings.Replace(otherSource, "-x", "0 - x", 1))

	second := planProject(t, project)
	requireOK(t, second)

	for dir, wantReused := range map[string]bool{"lib": true, "app": true, "other": false} {
		reused, total := second.reusedIn(dir)
		if total == 0 {
			t.Fatalf("%s has no results", dir)
		}

		if (reused == total) != wantReused || (!wantReused && reused != 0) {
			t.Errorf("%s: %d of %d results reused, want reused = %v", dir, reused, total, wantReused)
		}
	}
}

// checkFreshRerunsEverything checks that --fresh ignores the stored verdicts
// and still writes new ones.
func checkFreshRerunsEverything(t *testing.T, project string, first reuseRun) {
	t.Helper()

	second := runProject(t, project, &RunOptions{Fresh: true})
	requireOK(t, second)

	for _, res := range second.summary.Results {
		if res.Reused {
			t.Errorf("mutant %s was reused with --fresh", res.Mutant.ID)
		}
	}

	if second.executed() != first.executed() {
		t.Errorf("--fresh executed %d mutants, the first run %d", second.executed(), first.executed())
	}

	third := runProject(t, project, &RunOptions{})
	requireOK(t, third)

	if n := third.executed(); n != 0 {
		t.Errorf("a run after --fresh executed %d mutants: --fresh must still write results", n)
	}
}

// TestRun_InterruptKeepsTheFinishedPackages checks that results are stored as
// each package finishes: a run cancelled after its first package leaves that
// package's results behind, and the next run reuses them and runs the rest.
func TestRun_InterruptKeepsTheFinishedPackages(t *testing.T) {
	project := appProject(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var finished []string

	interrupted := runProjectContext(ctx, t, project, &RunOptions{Workers: 1}, func(e *Engine) {
		e.afterPackage = func(dir string) {
			finished = append(finished, dir)

			cancel()
		}
	})

	if interrupted.err == nil {
		t.Fatal("the cancelled run did not fail")
	}

	if len(finished) != 1 {
		t.Fatalf("%d packages finished before the cancellation took effect, want 1: %v", len(finished), finished)
	}

	done := filepath.Base(finished[0])

	resumed := runProject(t, project, &RunOptions{})
	requireOK(t, resumed)

	for _, dir := range []string{"lib", "app"} {
		reused, total := resumed.reusedIn(dir)
		if total == 0 {
			t.Fatalf("%s has no results", dir)
		}

		if dir == done && reused != total {
			t.Errorf("%s finished before the interruption but %d of %d results were reused", dir, reused, total)
		}

		if dir != done && reused != 0 {
			t.Errorf("%s did not finish before the interruption but %d of %d results were reused", dir, reused, total)
		}
	}

	if resumed.executed() == 0 {
		t.Error("the resumed run executed nothing, but a package had no results")
	}

	// That the tests of the finished package passed was stored with it.
	if !strings.Contains(resumed.output, skippedTests) {
		t.Errorf("the tests of %s ran again:\n%s", done, resumed.output)
	}
}
