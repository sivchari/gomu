package gomu

import (
	"cmp"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sivchari/gomu/internal/mutation"
)

// maxListed is how many places the end of a run lists.
const maxListed = 5

// nextSteps is what the commands that the end of a run suggests depend on.
type nextSteps struct {
	// dir is the directory that file names are written relative to.
	dir string
	// suffix is what a command must end with to find the module (see
	// moduleSuffix).
	suffix string
	// testArgs are the go test flags of the run.
	testArgs []string
	// noStore says that there are no stored results for the commands to read.
	noStore bool
}

// uncaught is the mutants at one place that the tests did not catch.
type uncaught struct {
	first   mutation.Result
	mutated []string
}

// writeNextSteps lists a few of the places where the tests did not catch a
// change, and the commands to go on with. It writes nothing when every mutant
// was caught.
func writeNextSteps(w io.Writer, decided []mutation.Result, next nextSteps) {
	places := uncaughtPlaces(decided)
	if len(places) == 0 {
		return
	}

	if len(places) > maxListed {
		fmt.Fprintf(w, "\nNot caught by the tests (%d of %d places):\n", maxListed, len(places))
	} else {
		fmt.Fprintf(w, "\nNot caught by the tests:\n")
	}

	for _, p := range places[:min(len(places), maxListed)] {
		m := p.first.Mutant

		file := m.FilePath
		if rel, err := filepath.Rel(next.dir, file); err == nil && filepath.IsLocal(rel) {
			file = filepath.ToSlash(rel)
		}

		mutated := strings.Join(p.mutated, " | ")

		note := ""
		if p.first.Status == mutation.StatusNotCovered {
			note = "  (no test runs this)"
		}

		fmt.Fprintf(w, "  %s:%d  %s -> %s%s\n", file, m.Line, shorten(m.Original), mutated, note)
	}

	if next.noStore {
		return
	}

	only := "gomu run --only " + places[0].first.Mutant.ID + next.suffix
	if len(next.testArgs) > 0 {
		only += " -- " + strings.Join(next.testArgs, " ")
	}

	list := "gomu survivors"
	if next.suffix != "" {
		list += next.suffix + "/..."
	}

	width := max(len(list), len(only))

	fmt.Fprintf(w, "\nNext:\n  %-*s  what each one changes and which test is missing\n  %-*s  check one after writing a test\n",
		width, list, width, only)
}

// uncaughtPlaces groups the survivors, and then the mutants no test runs, by
// the code they change, in source order.
func uncaughtPlaces(decided []mutation.Result) []uncaught {
	var left []mutation.Result

	for _, r := range decided {
		if r.Status == mutation.StatusSurvived || r.Status == mutation.StatusNotCovered {
			left = append(left, r)
		}
	}

	slices.SortStableFunc(left, func(a, b mutation.Result) int {
		return cmp.Or(
			// A test that runs the code is the closest to catching it.
			cmp.Compare(notCoveredRank(a), notCoveredRank(b)),
			strings.Compare(a.Mutant.FilePath, b.Mutant.FilePath),
			cmp.Compare(a.Mutant.Line, b.Mutant.Line),
			cmp.Compare(a.Mutant.Column, b.Mutant.Column),
		)
	})

	places := make([]uncaught, 0, len(left))

	for _, r := range left {
		mutated := shorten(r.Mutant.Mutated)
		if mutated == "" {
			mutated = "(removed)"
		}

		if n := len(places); n > 0 && samePlace(places[n-1].first, r) {
			places[n-1].mutated = append(places[n-1].mutated, mutated)

			continue
		}

		places = append(places, uncaught{first: r, mutated: []string{mutated}})
	}

	return places
}

func notCoveredRank(r mutation.Result) int {
	if r.Status == mutation.StatusNotCovered {
		return 1
	}

	return 0
}

func samePlace(a, b mutation.Result) bool {
	x, y := a.Mutant, b.Mutant

	return a.Status == b.Status && x.FilePath == y.FilePath && x.Line == y.Line && x.Column == y.Column && x.Original == y.Original
}
