package execution

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// fixedDirTest makes a directory of a fixed name in the package directory and
// fails when another process is using it, as TestDeadcodeElimination of cobra
// does.
const fixedDirTest = `package m

import (
	"os"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if err := os.Mkdir("busy", 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove("busy")

	time.Sleep(200 * time.Millisecond)

	if Add(1, 0) != 1 {
		t.Fatal("wrong")
	}
}
`

// survivor is a function whose mutants the test above cannot tell apart, so
// that any of them reported killed was killed by another process.
const survivor = `package m

func Add(a, b int) int {
	if b > 100 {
		return a - b
	}
	return a + b
}
`

// runIsolated runs the mutants of the module with four workers and returns
// the results and what was warned.
func runIsolated(t *testing.T, mode Mode, files map[string]string) ([]mutation.Result, string) {
	t.Helper()

	bc, mutants := module(t, files, "a.go")
	e := engineFor(t, bc, mode)

	var warnings strings.Builder

	e.SetWarnWriter(&warnings)

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	return results, warnings.String()
}

// TestRunAll_FixedPathsInThePackageDirectoryDoNotCollide runs tests that
// would fail for each other in one directory.
func TestRunAll_FixedPathsInThePackageDirectoryDoNotCollide(t *testing.T) {
	t.Parallel()

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			results, warnings := runIsolated(t, mode, map[string]string{"a.go": survivor, "a_test.go": fixedDirTest})

			survived := 0

			for _, r := range results {
				if r.Status == mutation.StatusSurvived {
					survived++
				}

				if strings.Contains(r.Output, "file exists") {
					t.Errorf("%s was killed by another process: %s", r.Mutant.Description, r.Output)
				}
			}

			if survived == 0 {
				t.Errorf("no mutant survived: %+v", results)
			}

			if strings.Contains(warnings, "Note:") {
				t.Errorf("warnings: %s", warnings)
			}
		})
	}
}

// A collision need not fail the tests. Like a server that ignores a bind
// error, the second process carries on, leaving evidence of the overlap.
func TestRunAll_OneProcessPerPackage(t *testing.T) {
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
	_ = Sub(2, 1)
	if Add(1, 2) != 3 {
		t.Error("wrong")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": test}, "a.go")
	add := mutantAt(t, mutants, addSrc, "func Add", "+", "-")
	sub := mutantAt(t, mutants, addSrc, "func Sub", "-", "+")
	picked := []mutation.Mutant{mutants[add], mutants[sub]}

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		e := engineFor(t, bc, mode)

		got, err := e.RunAll(t.Context(), picked, 4, 60, nil)
		if err != nil {
			t.Fatal(err)
		}

		if got[0].Status != mutation.StatusKilled || got[1].Status != mutation.StatusSurvived {
			t.Errorf("%s: Add %s, Sub %s", mode, got[0].Status, got[1].Status)
		}

		if _, err := os.Stat(filepath.Join(shared, "overlap")); !os.IsNotExist(err) {
			t.Fatalf("%s: two test processes ran at once: %v", mode, err)
		}
	}
}

// TestRunAll_TestsThatNeedTheSourceDirectoryRunInIt reads what a copy leaves
// out.
func TestRunAll_TestsThatNeedTheSourceDirectoryRunInIt(t *testing.T) {
	t.Parallel()

	test := `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if _, err := os.Stat(".git"); err != nil {
		t.Skip("not a checkout")
	}
	if Add(1, 2) != 3 {
		t.Fatal("wrong")
	}
}
`

	results, warnings := runIsolated(t, ModeSchemata, map[string]string{"a.go": survivor, "a_test.go": test, ".git/HEAD": "ref"})

	killed := 0

	for _, r := range results {
		if r.Status == mutation.StatusKilled {
			killed++
		}
	}

	if killed == 0 || !strings.Contains(warnings, "in the source directory, not in copies") {
		t.Errorf("%d mutants killed, warnings %q", killed, warnings)
	}
}

func TestRunAll_VerboseCopyCheckDoesNotFailTheBaseline(t *testing.T) {
	t.Parallel()

	const tests = `package m

import "testing"

func TestAdd(t *testing.T) {
	if testing.Verbose() {
		t.Fatal("verbose mode is unsupported")
	}
	if Add(1, 2) != 3 {
		t.Fatal("Add")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": tests}, "a.go")
	i := mutantAt(t, mutants, addSrc, "func Add", "+", "-")
	e := engineFor(t, bc, ModeSchemata)

	var warnings strings.Builder

	e.SetWarnWriter(&warnings)

	results, err := e.RunAll(t.Context(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := results[0]; got.Status != mutation.StatusKilled || got.Engine != string(ModeSchemata) ||
		e.Stats().BaselineFailures != 0 {
		t.Errorf("got %s in %s (%s), want KILLED in schemata", got.Status, got.Engine, got.Error)
	}

	if !strings.Contains(warnings.String(), "verbose check for skipped tests did not pass") {
		t.Errorf("the verbose check should explain why the copy was not used: %q", warnings.String())
	}
}

// TestRunAll_WhatAMutantWritesDoesNotReachTheNext makes a test leave a file
// behind only when the code is mutated.
func TestRunAll_WhatAMutantWritesDoesNotReachTheNext(t *testing.T) {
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

	results, err := e.RunAll(context.Background(), mutants, 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range results {
		if strings.Contains(r.Output, "a file another run left") {
			t.Errorf("%s saw what another mutant wrote", r.Mutant.Description)
		}
	}

	if e.Stats().Restored == 0 {
		t.Error("no copy was restored")
	}

	if _, err := os.Stat(filepath.Join(filepath.Dir(mutants[0].FilePath), "left")); err == nil {
		t.Error("a mutant's test wrote into the source directory")
	}
}
