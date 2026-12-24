package execution

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

// TestSelection_ListsTheFunctionsAVerdictDependsOn checks, for each way a test
// can reach a mutant, which functions the result says its verdict depends on.
func TestSelection_ListsTheFunctionsAVerdictDependsOn(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	dir := filepath.Dir(mutants[0].FilePath)

	e := engineFor(t, bc, ModeSchemata)
	e.SetTracked(map[string][]string{dir: {filepath.Join(dir, "a_test.go")}})

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	at := func(where, original, mutated string) mutation.Result {
		return results[mutantAt(t, mutants, selectionSrc, where, original, mutated)]
	}

	has := func(r mutation.Result, names ...string) {
		t.Helper()

		for _, name := range names {
			if !slices.Contains(r.Functions, name) {
				t.Errorf("%s: the verdict does not depend on %s: %v", r.Mutant.Function, name, r.Functions)
			}
		}
	}

	lacks := func(r mutation.Result, names ...string) {
		t.Helper()

		for _, name := range names {
			if slices.Contains(r.Functions, name) {
				t.Errorf("%s: the verdict depends on %s: %v", r.Mutant.Function, name, r.Functions)
			}
		}
	}

	// One test runs Par: its verdict follows Par and that test, no other.
	par := at("return a * 3", "*", "/")
	has(par, "Par", "TestPar")
	lacks(par, "Double", "Set", "Get", "Hello", "TestSet", "TestHello", "Never")

	// Every test judges what init and TestMain run, so what any test enters
	// matters to it.
	boot := at("return k + 1", "+", "-")
	has(boot, "initCfg", "Par", "Double", "Set", "TestPar", "TestMain", "setup")
	lacks(boot, "Never")

	// What no test runs depends on whatever any test enters: one of them might
	// come to run it.
	never := at("return a + 100", "+", "-")
	if never.Status != mutation.StatusNotCovered {
		t.Fatalf("Never: %s", never.Status)
	}

	has(never, "Never", "Par", "Double", "TestPar", "TestMain")

	// A function literal belongs to the function that holds it.
	double := at("return x + x", "+", "-")
	has(double, "Double", "FuzzDouble")
	lacks(double, "Par", "Set")
}

// TestSelection_ListsNoFunctionsUnlessAskedTo says that a verdict that does
// not follow functions is told apart from one that follows none.
func TestSelection_ListsNoFunctionsUnlessAskedTo(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")

	results, _, _ := selectionRun(t, bc, mutants, true)

	for _, r := range results {
		if r.Functions != nil {
			t.Errorf("%s: %v", r.Mutant.Function, r.Functions)
		}
	}
}

func TestUnitFuncs_FollowsThePassesOfEachUnit(t *testing.T) {
	units := []unit{{"TestA", 1}, {"TestB", 2}, {"TestC", 3}}

	rec := func(counts map[int]int64, global ...int) *schemata.Record {
		r := &schemata.Record{Count: counts, Test: map[int]bool{}, Global: map[int]bool{}}
		for _, k := range global {
			r.Global[k] = true
		}

		return r
	}

	// Key 1 is a site. Keys 10 to 14 are the entries of F, G, H, I and J: TestA
	// enters F and G, TestC enters G and, outside any test, I, TestB enters H,
	// and no test enters J.
	sel := newSelection(units, []*schemata.Record{
		rec(map[int]int64{1: 1, 10: 1, 11: 2}),
		rec(map[int]int64{12: 1}),
		rec(map[int]int64{11: 1, 13: 3}, 13),
	})

	sel.trackFunctions(10, []string{"F", "G", "H", "I", "J"})

	if got, want := sel.functionsFor("F", sel.passes[1], false), []string{"F", "G", "I"}; !slices.Equal(got, want) {
		t.Errorf("a site only TestA passes: %v, want %v", got, want)
	}

	if got, want := sel.functionsFor("", sel.passes[1], false), []string{"F", "G", "I"}; !slices.Equal(got, want) {
		t.Errorf("a mutant outside any function: %v, want %v", got, want)
	}

	if got, want := sel.functionsFor("J", nil, false), []string{"F", "G", "H", "I", "J"}; !slices.Equal(got, want) {
		t.Errorf("no test passes it: %v, want %v", got, want)
	}

	if got, want := sel.functionsFor("H", sel.passes[1], true), []string{"F", "G", "H", "I"}; !slices.Equal(got, want) {
		t.Errorf("run by everyone: %v, want %v", got, want)
	}

	plain := newSelection(units, []*schemata.Record{rec(map[int]int64{1: 1}), rec(nil), rec(nil)})
	if plain.functionsFor("F", plain.passes[1], false) != nil {
		t.Error("a selection that does not track functions lists some")
	}
}
