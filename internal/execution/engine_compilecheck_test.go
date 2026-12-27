package execution

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/compilecheck"
	"github.com/sivchari/gomu/internal/mutation"
)

const checkedSource = `package m

import "errors"

func Pick(x int) int {
	if x > 0 {
		return 1
	}

	return 2
}

func Fail() error {
	err := errors.New("boom")

	return err
}

func Kind(x int) string {
	switch x {
	case 1:
		return "one"
	case 2:
		return "two"
	}

	return ""
}

func Sign(x int) int {
	if x > 0 {
		return 1
	} else {
		return -1
	}
}
`

const checkedTest = `package m

import "testing"

func TestPick(t *testing.T) {
	if Pick(1) != 1 || Pick(0) != 2 {
		t.Fatal("Pick")
	}
}

func TestFail(t *testing.T) {
	if Fail() == nil {
		t.Fatal("Fail")
	}
}

func TestKind(t *testing.T) {
	if Kind(1) != "one" || Kind(2) != "two" || Kind(3) != "" {
		t.Fatal("Kind")
	}
}
`

// checkedBrokenTest does not build, whatever the production code does.
const checkedBrokenTest = `package m

import "testing"

func TestPick(t *testing.T) {
	if Pick(1) != undefinedSymbol {
		t.Fatal("unreachable")
	}
}
`

// checkedModule writes the fixture module and returns the mutants generated for
// it and a checker for it. Type information comes from
// the same load the checker uses.
func checkedModule(t *testing.T, test string) ([]mutation.Mutant, *compilecheck.Checker) {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := newTestModule(t, map[string]string{"main.go": checkedSource, "main_test.go": test})

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	gen, err := mutation.New()
	if err != nil {
		t.Fatalf("mutation.New: %v", err)
	}

	gen.SetBuildContext(bc)

	path := filepath.Join(dir, "main.go")

	mutants, err := gen.GenerateMutants(path)
	if err != nil {
		t.Fatalf("GenerateMutants: %v", err)
	}

	return mutants, compilecheck.New(bc)
}

// TestRunSingleMutation_NotViableWithoutGo checks that mutants go/types
// rejects are classified without starting the go command: with an empty PATH
// any attempt to run it would end in StatusError.
func TestRunSingleMutation_NotViableWithoutGo(t *testing.T) {
	mutants, checker := checkedModule(t, checkedTest)

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	defer engine.Close()

	engine.SetCompileChecker(checker)

	// Not parallel: t.Setenv changes the environment of the whole process.
	t.Setenv("PATH", "")

	cases := []struct {
		name   string
		match  func(mutation.Mutant) bool
		reason string
	}{
		// Emptying the else block leaves an if without else, which does not
		// end the function. The body of a function with results is never
		// emptied, so it is not the way to get here.
		{"emptied else without return", func(m mutation.Mutant) bool {
			return m.Type == "empty_block" && strings.HasPrefix(m.Description, "Remove all") && m.Line == 33
		}, "missing return"},
		{"returned err replaced by nil", func(m mutation.Mutant) bool { return m.Type == "error_nilify" }, "declared and not used"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			found := false

			for _, m := range mutants {
				if !tt.match(m) {
					continue
				}

				found = true

				result := engine.runSingleMutation(m, 60)
				if result.Status != mutation.StatusNotViable {
					t.Errorf("%s: status = %v, want %v\nError: %s", m.Description, result.Status, mutation.StatusNotViable, result.Error)
				}

				if !strings.Contains(result.Output, tt.reason) {
					t.Errorf("%s: output %q does not contain %q", m.Description, result.Output, tt.reason)
				}
			}

			if !found {
				t.Fatal("no mutant matched")
			}
		})
	}
}

// TestRunSingleMutation_CheckerAgreesWithGoBuild runs every mutant of the
// fixture with and without the checker: the status must not depend on whether
// go/types or go build decided viability.
func TestRunSingleMutation_CheckerAgreesWithGoBuild(t *testing.T) {
	mutants, checker := checkedModule(t, checkedTest)

	if len(mutants) < 20 {
		t.Fatalf("only %d mutants generated; the fixture should exercise many mutators", len(mutants))
	}

	withChecker, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	// Not deferred: the parallel subtests run after this function returns.
	t.Cleanup(func() { _ = withChecker.Close() })

	withChecker.SetCompileChecker(checker)

	plain, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}

	t.Cleanup(func() { _ = plain.Close() })

	notViable := 0

	for _, m := range mutants {
		t.Run(m.ID, func(t *testing.T) {
			t.Parallel()

			want := plain.runSingleMutation(m, 60)
			got := withChecker.runSingleMutation(m, 60)

			if got.Status != want.Status {
				t.Errorf("%s (%s): status with checker = %v, with go build = %v\nchecker: %s\ngo build: %s",
					m.Type, m.Description, got.Status, want.Status, got.Error, want.Error)
			}
		})

		if m.Type == "empty_block" || m.Type == "error_nilify" {
			notViable++
		}
	}

	if notViable == 0 {
		t.Error("fixture produced no mutant that fails to compile")
	}
}

// TestRunSingleMutation_CheckerKeepsTestBuildFailureAnError checks the fallback
// for a viable mutant whose test package does not build: go test says "[build
// failed]", go build accepts the package, so the result is an error and not a
// killed or not-viable mutant.
func TestRunSingleMutation_CheckerKeepsTestBuildFailureAnError(t *testing.T) {
	mutants, checker := checkedModule(t, checkedBrokenTest)

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	defer engine.Close()

	engine.SetCompileChecker(checker)

	for _, m := range mutants {
		if m.Type != "branch_condition" {
			continue
		}

		result := engine.runSingleMutation(m, 60)
		if result.Status != mutation.StatusError {
			t.Errorf("status = %v, want %v\nError: %s\nOutput: %s", result.Status, mutation.StatusError, result.Error, result.Output)
		}

		return
	}

	t.Fatal("no branch_condition mutant generated")
}
