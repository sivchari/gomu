package gomu

import (
	"strconv"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func result(id string, line int, original, mutated string, status mutation.Status) mutation.Result {
	return mutation.Result{
		Mutant: mutation.Mutant{ID: id, FilePath: "/m/a.go", Line: line, Column: 5, Original: original, Mutated: mutated},
		Status: status,
	}
}

func TestWriteNextSteps_AllKilledSaysNothing(t *testing.T) {
	var b strings.Builder

	writeNextSteps(&b, []mutation.Result{result("a", 1, "+", "-", mutation.StatusKilled)}, nextSteps{dir: "/m"})

	if b.Len() != 0 {
		t.Errorf("output = %q, want none", b.String())
	}
}

func TestWriteNextSteps_ListsFewSurvivorsAndCommands(t *testing.T) {
	decided := []mutation.Result{
		result("uncovered", 1, "+", "-", mutation.StatusNotCovered),
		result("up", 3, "10", "11", mutation.StatusSurvived),
		result("down", 3, "10", "9", mutation.StatusSurvived),
	}
	for i := range 8 {
		decided = append(decided, result("s"+strconv.Itoa(i), 10+i, "<", "<=", mutation.StatusSurvived))
	}

	var b strings.Builder

	writeNextSteps(&b, decided, nextSteps{dir: "/m", testArgs: []string{"-tags=x"}})

	want := `
Not caught by the tests (5 of 10 places):
  a.go:3  10 -> 11 | 9
  a.go:10  < -> <=
  a.go:11  < -> <=
  a.go:12  < -> <=
  a.go:13  < -> <=

Next:
  gomu survivors                 what each one changes and which test is missing
  gomu run --only up -- -tags=x  check one after writing a test
`
	if b.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", b.String(), want)
	}
}
