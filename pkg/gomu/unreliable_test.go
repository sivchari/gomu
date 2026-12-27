package gomu

import (
	"errors"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// flakyTest is the test of the projects here that fails only sometimes.
const flakyTest = "TestFlaky"

// TestRun_ATestThatIsLeftOutIsShownAndNotStored checks what a run says and
// keeps of a test that fails on the original code and passes with the mutants
// switched in.
func TestRun_ATestThatIsLeftOutIsShownAndNotStored(t *testing.T) {
	project, _ := aloneProject(t, `
func Half(x int) int { return x / 2 }

// Size has a mutant that cannot be switched at run time.
func Size() int {
	const n = 2 * 3

	return n
}
`)

	writeProjectFile(t, project, "flaky_test.go", `package calc

import (
	"os"
	"testing"
)

func TestSize(t *testing.T) {
	if Size() != 6 {
		t.Fatal("Size")
	}
}

func TestHalf(t *testing.T) { _ = Half(4) }

func TestFlaky(t *testing.T) {
	_ = Half(4)

	if os.Getenv("GOMU_ACTIVE") == "" && os.Getenv("GOMU_RECORD") == "" {
		t.Fatal("flaky")
	}
}
`)

	first := runProject(t, project, &RunOptions{})
	requireOK(t, first)

	if left := first.summary.UnreliableTests; len(left) != 1 || left[0].Test != flakyTest || left[0].Package == "" {
		t.Errorf("the report lists %+v", left)
	}

	if !strings.Contains(first.output, "Left out TestFlaky") {
		t.Errorf("the output does not say TestFlaky was left out\n%s", first.output)
	}

	survivors := map[string]bool{}

	for _, r := range first.summary.Results {
		if len(r.LeftOut) > 0 && r.Status == mutation.StatusSurvived {
			survivors[r.Mutant.ID] = true
		}
	}

	if len(survivors) == 0 {
		t.Fatalf("no survivor that TestFlaky runs\n%s", first.output)
	}

	// Whether the test can be trusted another time is not known, so neither
	// is what was decided without it.
	for _, entry := range storedEntries(t, project) {
		if survivors[entry.ID] {
			t.Errorf("the survivor %s of line %d was stored", entry.ID, entry.Line)
		}
	}

	second := runProject(t, project, &RunOptions{})
	requireOK(t, second)

	if strings.Contains(second.output, skippedTests) {
		t.Errorf("the tests were taken to have passed\n%s", second.output)
	}
}

// TestRun_ATestThatWasLeftOutStaysSoWhereEveryVerdictIsReused checks the runs
// after one that left a test out and stored every verdict. They have no mutant
// to run, so one "go test" is all that says whether the tests pass, and one run
// cannot tell again that the test fails only sometimes.
func TestRun_ATestThatWasLeftOutStaysSoWhereEveryVerdictIsReused(t *testing.T) {
	project, _ := aloneProject(t, `
// Size has a mutant that cannot be switched at run time, so that "go test" runs
// for it, which is where TestFlaky fails.
func Size() int {
	const n = 2 * 3

	return n
}
`)

	// TestFlaky runs nothing that is mutated: no verdict depends on it.
	writeProjectFile(t, project, "flaky_test.go", `package calc

import (
	"os"
	"testing"
)

func TestSize(t *testing.T) {
	if Size() != 6 || os.Getenv("CALC_BROKEN") != "" {
		t.Fatal("Size")
	}
}

func TestFlaky(t *testing.T) {
	if os.Getenv("GOMU_ACTIVE") == "" && os.Getenv("GOMU_RECORD") == "" {
		t.Fatal("flaky")
	}
}
`)

	reused := func(name string) {
		t.Helper()

		r := runProject(t, project, &RunOptions{})
		requireOK(t, r)

		for _, m := range r.summary.Results {
			if !m.Reused {
				t.Fatalf("%s: a mutant of line %d ran again\n%s", name, m.Mutant.Line, r.output)
			}
		}

		if left := r.summary.UnreliableTests; len(left) != 1 || left[0].Test != flakyTest || left[0].Output == "" {
			t.Errorf("%s: the report lists %+v", name, left)
		}
	}

	first := runProject(t, project, &RunOptions{})
	requireOK(t, first)

	if left := first.summary.UnreliableTests; len(left) != 1 || left[0].Test != flakyTest {
		t.Fatalf("the report lists %+v\n%s", left, first.output)
	}

	reused("the second run")
	reused("the third run")

	// The other tests still have to pass.
	t.Setenv("CALC_BROKEN", "1")

	if r := runProject(t, project, &RunOptions{}); !errors.Is(r.err, ErrTestsDoNotPass) {
		t.Errorf("broken: err = %v, want ErrTestsDoNotPass\n%s", r.err, r.output)
	}

	t.Setenv("CALC_BROKEN", "")
	reused("after the tests are mended")
}
