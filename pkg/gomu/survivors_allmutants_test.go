package gomu

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// orderSource and orderTest give a comparison whose ">" mutant, which only the
// full set has, survives next to "!=", which both sets have.
const (
	orderSource = `package order

// Less reports whether a is below b.
func Less(a, b int) bool {
	return a < b
}
`

	orderTest = `package order

import "testing"

func TestLess(t *testing.T) {
	if Less(2, 2) {
		t.Fatal("Less(2, 2)")
	}
}
`
)

// survivorOf returns the stored entry of order.go that survived with mutated.
func survivorOf(t *testing.T, root, mutated string) (results.Entry, bool) {
	t.Helper()

	for _, e := range entriesWithStatus(storedEntries(t, root), mutation.StatusSurvived) {
		if e.File == "order/order.go" && e.Mutated == mutated {
			return e, true
		}
	}

	return results.Entry{}, false
}

// TestRun_AfterAllMutants runs both packages once with --all-mutants and checks
// what follows such a run, each case on a copy of its own.
func TestRun_AfterAllMutants(t *testing.T) {
	base := agentProject(t)
	writeProjectFile(t, base, "order/order.go", orderSource)
	writeProjectFile(t, base, "order/order_test.go", orderTest)

	if run := runProject(t, base, &RunOptions{AllMutants: true}); run.err != nil {
		t.Fatalf("run: %v\n%s", run.err, run.output)
	}

	t.Run("survivors follow the mutant set of the last run", func(t *testing.T) {
		checkSurvivorsFollowTheMutantSet(t, copyProject(t, base))
	})

	t.Run("a run of the minimal set takes nothing over", func(t *testing.T) {
		run := planProject(t, copyProject(t, base))
		requireOK(t, run)

		for _, r := range run.summary.Results {
			if r.Reused {
				t.Errorf("%s was taken over from a run with --all-mutants", r.Mutant.Description)
			}
		}
	})
}

func checkSurvivorsFollowTheMutantSet(t *testing.T, root string) {
	t.Helper()

	fullOnly, ok := survivorOf(t, root, ">")
	if !ok {
		t.Fatalf("the > mutant of Less does not survive: %+v", storedEntries(t, root))
	}

	both, ok := survivorOf(t, root, "!=")
	if !ok {
		t.Fatalf("the != mutant of Less does not survive: %+v", storedEntries(t, root))
	}

	text, err := survivorsOf(t, root, "./...", "text")
	if err != nil {
		t.Fatal(err)
	}

	if want := "Check: gomu run --only " + fullOnly.ID + "\n"; !strings.Contains(text, want) {
		t.Errorf("after a run with --all-mutants the output lacks %q:\n%s", want, text)
	}

	// --only needs no --all-mutants for a mutant of the set of the last run.
	out, err := runOnly(t, root, fullOnly.ID)
	if !errors.Is(err, ErrMutantsRemain) || !strings.Contains(out, fullOnly.ID+" SURVIVED") {
		t.Fatalf("run --only: %v\n%s", err, out)
	}

	// A run of the minimal set over the other package leaves the entries of
	// order.go from the full set in the store, and they are not listed.
	if run := runProject(t, filepath.Join(root, "limit"), &RunOptions{}); run.err != nil {
		t.Fatalf("run: %v\n%s", run.err, run.output)
	}

	if _, ok := survivorOf(t, root, ">"); !ok {
		t.Fatal("the entry of the untouched file is gone, so nothing is filtered")
	}

	text, err = survivorsOf(t, root, "./...", "text")
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(text, fullOnly.ID) {
		t.Errorf("a mutant of the full set is listed after a run of the minimal set:\n%s", text)
	}

	if !strings.Contains(text, both.ID) || strings.Contains(text, "[stale]") {
		t.Errorf("want the mutant of both sets and nothing stale:\n%s", text)
	}
}
