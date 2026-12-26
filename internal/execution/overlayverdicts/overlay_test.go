package overlayverdicts

import (
	"context"
	"flag"
	"testing"

	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/execution/internal/verdicts"
)

var update = flag.Bool("update", false, "rewrite the verdicts under testdata/verdicts of internal/execution from the overlay engine")

// testdata is where the verdicts and the fixture that both engines judge are.
const testdata = verdicts.Testdata("../testdata")

// checkOverlay runs the mutants of c with the overlay engine, which must give
// each of them exactly the recorded verdict. With -update it records them.
func checkOverlay(t *testing.T, c verdicts.Run) {
	t.Helper()

	e, err := execution.New()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = e.Close() })

	e.SetBuildContext(c.BuildContext)
	e.SetMode(execution.ModeOverlay)
	e.SetTestArgs(c.TestArgs)

	results, err := e.RunAll(context.Background(), c.Mutants, c.Workers, c.Timeout, nil)
	if err != nil {
		t.Fatalf("overlay RunAll: %v", err)
	}

	if *update {
		c.Record(t, results)

		return
	}

	keys := c.Keys(t)

	for i, want := range c.Verdicts(t) {
		if got := results[i]; got.Status != want {
			t.Errorf("%s: overlay %s, recorded %s\n%s\n%s", keys[i], got.Status, want, got.Error, got.Output)
		}
	}
}

func TestOverlay_Statements(t *testing.T) {
	checkOverlay(t, testdata.Diff(t, "statements"))
}

func TestOverlay_Operators(t *testing.T) {
	checkOverlay(t, testdata.Diff(t, "operators"))
}

func TestOverlay_Loops(t *testing.T) {
	checkOverlay(t, testdata.Diff(t, "loops"))
}

func TestOverlay_Conditions(t *testing.T) {
	checkOverlay(t, testdata.Diff(t, "conditions"))
}

func TestOverlay_OldModule(t *testing.T) {
	t.Parallel()

	checkOverlay(t, testdata.OldModule(t))
}

func TestOverlay_Selection(t *testing.T) {
	t.Parallel()

	checkOverlay(t, testdata.Selection(t))
}

func TestOverlay_TestFlags(t *testing.T) {
	t.Parallel()

	for _, tt := range verdicts.FlagRuns {
		t.Run(tt.Name, func(t *testing.T) {
			checkOverlay(t, testdata.TestFlags(t, tt))
		})
	}
}
