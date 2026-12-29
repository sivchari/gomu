package execution

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/execution/internal/verdicts"
	"github.com/sivchari/gomu/internal/mutation"
)

const (
	selectionSrc  = verdicts.SelectionSrc
	selectionTest = verdicts.SelectionTest
)

// mutantAt returns the index of the mutant on the line containing where.
func mutantAt(t *testing.T, mutants []mutation.Mutant, src, where, original, mutated string) int {
	t.Helper()

	for i, l := range strings.Split(src, "\n") {
		if !strings.Contains(l, where) {
			continue
		}

		for j, m := range mutants {
			if m.Line == i+1 && m.Original == original && m.Mutated == mutated {
				return j
			}
		}

		break
	}

	t.Fatalf("no mutant on the line containing %q changes %q into %q", where, original, mutated)

	return 0
}

// sameSet reports whether a and b hold the same strings in any order.
func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)

	return slices.Equal(a, b)
}

func TestRunAll_ReportsCoverageAndJudgesReachedMutants(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	cases := []struct {
		where, original, mutated string
		status                   mutation.Status
		killedBy                 string
		covered                  []string
	}{
		{"return k + 1", "+", "-", mutation.StatusKilled, "TestBoot", nil},
		{"booted = n + 3", "+", "-", mutation.StatusKilled, "TestBoot", nil},
		{"ch <- k + 1", "+", "-", mutation.StatusKilled, "TestAsync", nil},
		{"func Set(", "*", "+", mutation.StatusKilled, "TestGet", []string{"TestSet"}},
		{"func Get()", "/", "*", mutation.StatusKilled, "TestGet", []string{"TestGet"}},
		{"return a * 3", "*", "/", mutation.StatusKilled, "TestPar", []string{"TestPar"}},
		{"return x + x", "+", "-", mutation.StatusKilled, "FuzzDouble", []string{"FuzzDouble"}},
		{"return a + 100", "+", "-", mutation.StatusNotCovered, "", nil},
		{"\ti++", "++", "--", mutation.StatusTimedOut, "", []string{"TestSpin"}},
		{`func Hello()`, `"hi"`, `""`, mutation.StatusKilled, "", []string{"ExampleHello", "TestHello"}},
	}

	chosen := make([]mutation.Mutant, len(cases))
	for i, c := range cases {
		chosen[i] = mutants[mutantAt(t, mutants, selectionSrc, c.where, c.original, c.mutated)]
	}

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(t.Context(), chosen, 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i, c := range cases {
		got := results[i]
		if got.Status != c.status || c.killedBy != "" && got.KilledBy != c.killedBy {
			t.Errorf("%s: %s killed by %q (%s); want %s, killer %q", c.where, got.Status, got.KilledBy, got.Error, c.status, c.killedBy)
		}

		if !slices.Equal(got.CoveredBy, c.covered) {
			t.Errorf("%s: covered by %v, want %v", c.where, got.CoveredBy, c.covered)
		}
	}

	if stats := e.Stats(); stats.Phases[PhaseRecord].Processes != 1 || stats.NotCovered != 1 ||
		stats.Phases[PhaseMutants].Processes != len(cases)-1 {
		t.Errorf("stats = %+v; want one record and one run per reached mutant", stats)
	}
}

func TestRunAll_UsesTheTestFlags(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")
	i := mutantAt(t, mutants, addSrc, "func Add", "+", "-")
	e := engineFor(t, bc, ModeSchemata, "-run", "^TestSub$", "-short")

	results, err := e.RunAll(t.Context(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if stats := e.Stats(); results[0].Status != mutation.StatusSurvived ||
		stats.Phases[PhaseRecord].Processes != 0 || stats.Phases[PhaseMutants].Processes != 1 {
		t.Errorf("status %s, stats %+v; want one run of the user-selected suite", results[0].Status, stats)
	}
}

func TestRunAll_AgreesWithTheOverlayOnCoveredAndUncoveredSites(t *testing.T) {
	t.Parallel()

	c := testdata.Selection(t)
	want := c.Verdicts(t)
	got, e := runSchemata(t, c)

	for i, m := range c.Mutants {
		if !sameVerdict(got[i].Status, want[i]) {
			t.Errorf("%d:%d %s: schemata %s (%s), overlay %s\n%s", m.Line, m.Column, m.Description, got[i].Status, got[i].Engine, want[i], got[i].Output)
		}
	}

	if stats := e.Stats(); stats.Switched == 0 || stats.NotCovered == 0 {
		t.Errorf("stats = %+v", stats)
	}
}

func TestRunAll_VerifiesCoveredAndUncoveredSites(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	mutants = []mutation.Mutant{
		mutants[mutantAt(t, mutants, selectionSrc, "return a + 100", "+", "-")],
		mutants[mutantAt(t, mutants, selectionSrc, "return a * 3", "*", "/")],
		mutants[mutantAt(t, mutants, selectionSrc, "for i < n", "<", "!=")],
		mutants[mutantAt(t, mutants, selectionSrc, "\ti++", "++", "--")],
	}

	e := engineFor(t, bc, ModeSchemata)
	e.SetVerify(len(mutants))

	var warnings bytes.Buffer

	e.SetWarnWriter(&warnings)

	results, err := e.RunAll(t.Context(), mutants, 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i, want := range []mutation.Status{
		mutation.StatusNotCovered, mutation.StatusKilled, mutation.StatusSurvived, mutation.StatusTimedOut,
	} {
		if results[i].Status != want {
			t.Errorf("%s: %s, want %s", results[i].Mutant.Description, results[i].Status, want)
		}
	}

	stats := e.Stats()
	if stats.Verified != len(mutants) || stats.Mismatches != 0 || stats.NotCovered != 1 {
		t.Errorf("stats = %+v\n%s", stats, warnings.String())
	}
}
