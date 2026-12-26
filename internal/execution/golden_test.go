package execution

import (
	"context"
	"testing"

	"github.com/sivchari/gomu/internal/execution/internal/verdicts"
	"github.com/sivchari/gomu/internal/mutation"
)

// Both engines must judge every mutant of a verdicts.Run alike. The tests here
// compare the schemata engine with the recorded verdicts of the overlay engine,
// so that they do not build a program for each mutant; the package
// overlayverdicts checks the record and rewrites it.

// testdata is where the verdicts and the fixture that both engines judge are.
const testdata = verdicts.Testdata("testdata")

// runSchemata runs the mutants of c with the schemata engine, and returns the
// results and the engine, which is closed when the test ends.
func runSchemata(t *testing.T, c verdicts.Run) ([]mutation.Result, *Engine) {
	t.Helper()

	e := engineFor(t, c.BuildContext, ModeSchemata, c.TestArgs...)

	results, err := e.RunAll(context.Background(), c.Mutants, c.Workers, c.Timeout, nil)
	if err != nil {
		t.Fatalf("%s RunAll: %v", e.mode, err)
	}

	return results, e
}
