package execution

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestRunAll_ListsFunctionsOnlyForUncoveredMutants(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")
	never := mutantAt(t, mutants, selectionSrc, "return a + 100", "+", "-")
	par := mutantAt(t, mutants, selectionSrc, "return a * 3", "*", "/")
	dir := filepath.Dir(mutants[never].FilePath)

	e := engineFor(t, bc, ModeSchemata)
	e.SetTracked(map[string][]string{dir: {filepath.Join(dir, "a_test.go")}})

	results, err := e.RunAll(t.Context(), []mutation.Mutant{mutants[never], mutants[par]}, 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := results[0]; got.Status != mutation.StatusNotCovered {
		t.Fatalf("Never: %s", got.Status)
	}

	for _, name := range []string{"Never", "Par", "Double", "TestPar", "TestMain"} {
		if !slices.Contains(results[0].Functions, name) {
			t.Errorf("uncovered mutant does not track %s: %v", name, results[0].Functions)
		}
	}

	if got := results[1]; got.Status != mutation.StatusKilled || got.Functions != nil {
		t.Errorf("Par: %s, functions %v; want a verdict that depends on the whole package", got.Status, got.Functions)
	}
}

func TestRunAll_ListsNoFunctionsUnlessAskedTo(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": selectionSrc, "a_test.go": selectionTest}, "a.go")
	i := mutantAt(t, mutants, selectionSrc, "return a + 100", "+", "-")
	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(t.Context(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := results[0]; got.Status != mutation.StatusNotCovered || got.Functions != nil {
		t.Errorf("Never: %s, functions %v; want no function dependencies", got.Status, got.Functions)
	}
}
