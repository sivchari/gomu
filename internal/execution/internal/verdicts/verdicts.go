// Package verdicts holds the runs on which both engines of internal/execution
// must judge every mutant alike, and reads and records their verdicts. Only
// tests import it.
//
// The overlay engine is the reference: its verdicts are kept in
// testdata/verdicts of internal/execution, where a change of them shows in
// review. The package overlayverdicts checks them against the overlay engine,
// and the tests of internal/execution compare the schemata engine with them.
// Both take their mutants from here, so that what is checked is what is
// compared. This package must not import internal/execution, whose tests
// import it.
package verdicts

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

const header = "# Verdicts of the overlay engine, the reference of the schemata engine.\n" +
	"# Regenerate: go test ./internal/execution/overlayverdicts -run '^TestOverlay_' -update\n"

// Testdata is the testdata directory of internal/execution, as seen from the
// directory of the test that uses it.
type Testdata string

// Run is a set of mutants that both engines run.
type Run struct {
	// Name is the file in testdata/verdicts, without its extension.
	Name         string
	Dir          string
	BuildContext *analysis.BuildContext
	Mutants      []mutation.Mutant
	TestArgs     []string
	Workers      int
	Timeout      int
	// ErrorIsVerdict allows an error to be recorded, which otherwise says
	// that the machine could not run the mutant.
	ErrorIsVerdict bool

	testdata Testdata
}

// DiffDir returns the module whose parts Diff runs.
func (d Testdata) DiffDir() string {
	return filepath.Join(string(d), "diff")
}

// Diff returns the run of one of Parts, on a fresh copy of DiffDir.
func (d Testdata) Diff(t *testing.T, name string) Run {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	if runtime.GOOS == "windows" {
		t.Skip("the go wrapper is a shell script")
	}

	// A GOMU_ACTIVE left by an outer gomu run must reach nothing.
	t.Setenv("GOMU_ACTIVE", "outer:1")

	dir := copyTree(t, d.DiffDir())

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	mutants := fixtureMutants(t, dir, bc)
	if len(mutants) == 0 {
		t.Fatal("the fixture produced no mutants")
	}

	// Every mutator can be switched at run time; the few that are not in
	// SwitchedTypes show that mutants built on their own share a package with
	// switched ones. The whole fixture is thinned before the part is taken, so
	// that the parts together keep what one run of the fixture would.
	part := Parts[name]
	mutants = slices.DeleteFunc(thinOut(mutants, 12), func(m mutation.Mutant) bool {
		return !slices.Contains(part.Packages, filepath.Base(filepath.Dir(m.FilePath)))
	})

	return Run{Name: "diff_" + name, Dir: dir, BuildContext: bc, Mutants: mutants, Workers: 4, Timeout: 30, testdata: d}
}

// OldModule returns the run of the mutants of calc.go in a fresh copy of
// ProjectFiles.
func (d Testdata) OldModule(t *testing.T) Run {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := NewProject(t, ProjectFiles)

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	mutants := MutantsOf(t, bc, filepath.Join(dir, "calc.go"))
	if len(mutants) == 0 {
		t.Fatal("calc.go produced no mutants")
	}

	return Run{Name: "oldmodule", Dir: dir, BuildContext: bc, Mutants: mutants, Workers: 2, Timeout: 60, testdata: d}
}

// TestFlags returns the run of the mutants of AddSrc with the flags of f.
func (d Testdata) TestFlags(t *testing.T, f FlagRun) Run {
	t.Helper()

	bc, mutants := Module(t, map[string]string{"a.go": AddSrc, "a_test.go": AddTest}, "a.go")

	return Run{
		Name:         f.Verdicts,
		Dir:          filepath.Dir(mutants[0].FilePath),
		BuildContext: bc,
		Mutants:      mutants,
		TestArgs:     f.Args,
		Workers:      4,
		Timeout:      60,
		// Where no test runs, an error is the verdict.
		ErrorIsVerdict: f.Want == mutation.StatusError,
		testdata:       d,
	}
}

// Selection returns the run of the mutants of SelectionSrc that do not depend
// on state one test leaves for another.
func (d Testdata) Selection(t *testing.T) Run {
	t.Helper()

	bc, mutants := Module(t, map[string]string{"a.go": SelectionSrc, "a_test.go": SelectionTest}, "a.go")

	return Run{
		Name:         "selection",
		Dir:          filepath.Dir(mutants[0].FilePath),
		BuildContext: bc,
		Mutants:      WithoutSharedState(mutants),
		Workers:      4,
		Timeout:      60,
		testdata:     d,
	}
}

// Keys names each mutant of r by its file, position, kind and replacement.
// Mutants that share all of these are numbered in the order they were made.
func (r Run) Keys(t *testing.T) []string {
	t.Helper()

	keys := make([]string, len(r.Mutants))
	seen := make(map[string]int, len(r.Mutants))

	for i, m := range r.Mutants {
		rel, err := filepath.Rel(r.Dir, m.FilePath)
		if err != nil {
			t.Fatal(err)
		}

		key := fmt.Sprintf("%s:%d:%d %s: %s", filepath.ToSlash(rel), m.Line, m.Column, m.Type, m.Description)

		seen[key]++
		if n := seen[key]; n > 1 {
			key += fmt.Sprintf(" #%d", n)
		}

		keys[i] = key
	}

	return keys
}

func (r Run) path() string {
	return filepath.Join(string(r.testdata), "verdicts", r.Name+".txt")
}

// Verdicts returns the recorded verdict of each mutant of r. It fails the test
// when a mutant has no verdict, or a verdict has no mutant.
func (r Run) Verdicts(t *testing.T) []mutation.Status {
	t.Helper()

	data, err := os.ReadFile(r.path())
	if err != nil {
		t.Fatalf("read the verdicts (create them with the -update of overlayverdicts): %v", err)
	}

	recorded := map[string]mutation.Status{}

	for line := range strings.SplitSeq(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		status, key, ok := strings.Cut(line, " ")
		key = strings.TrimLeft(key, " ")

		if _, twice := recorded[key]; !ok || twice {
			t.Fatalf("%s: bad or repeated line %q", r.path(), line)
		}

		recorded[key] = mutation.Status(status)
	}

	keys := r.Keys(t)
	out := make([]mutation.Status, len(keys))

	for i, key := range keys {
		status, ok := recorded[key]
		if !ok {
			t.Errorf("%s: no verdict for the mutant %s", r.path(), key)
		}

		out[i] = status

		delete(recorded, key)
	}

	for _, key := range slices.Sorted(maps.Keys(recorded)) {
		t.Errorf("%s: there is no mutant %s", r.path(), key)
	}

	if t.Failed() {
		t.Fatal("the mutants and the recorded verdicts differ; see the -update of overlayverdicts")
	}

	return out
}

// Record writes the verdicts of results, in the order of the mutants of r.
func (r Run) Record(t *testing.T, results []mutation.Result) {
	t.Helper()

	var b strings.Builder

	b.WriteString(header)

	for i, key := range r.Keys(t) {
		if results[i].Status == mutation.StatusError && !r.ErrorIsVerdict {
			t.Fatalf("%s: an error is no verdict to record: %s\n%s", key, results[i].Error, results[i].Output)
		}

		fmt.Fprintf(&b, "%-10s %s\n", results[i].Status, key)
	}

	if err := os.MkdirAll(filepath.Dir(r.path()), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(r.path(), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}
