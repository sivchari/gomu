package gomu

import (
	"context"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// TestRun_InterruptKeepsTheDecidedVerdicts cancels a run after its first
// verdicts, in the middle of a package: those are kept, no mutant that was
// still open is stored, and the next run runs only the rest.
func TestRun_InterruptKeepsTheDecidedVerdicts(t *testing.T) {
	project := reuseProject(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	decided := make(map[string]mutation.Status)

	interrupted := runProjectContext(ctx, t, project, &RunOptions{Workers: 1}, func(e *Engine) {
		e.afterVerdict = func(r mutation.Result) {
			decided[r.Mutant.ID] = r.Status

			if len(decided) == 2 {
				cancel()
			}
		}
	})

	if interrupted.err == nil {
		t.Fatal("the cancelled run did not fail")
	}

	if want := "2 of "; !strings.Contains(interrupted.err.Error(), want) {
		t.Errorf("the error does not say how many verdicts are stored: %v", interrupted.err)
	}

	store, err := results.Open(project + "/.gomu/results.json")
	if err != nil {
		t.Fatal(err)
	}

	entries := store.Entries()
	if len(entries) != len(decided) {
		t.Errorf("%d entries stored, %d verdicts were decided", len(entries), len(decided))
	}

	for _, e := range entries {
		if e.Status != decided[e.ID] {
			t.Errorf("mutant %s is stored as %s, decided as %q", e.ID, e.Status, decided[e.ID])
		}
	}

	resumed := runProject(t, project, &RunOptions{})
	requireOK(t, resumed)

	if got := resumed.summary.ReusedMutants; got != len(decided) {
		t.Errorf("the resumed run reused %d verdicts, want %d\n%s", got, len(decided), resumed.output)
	}
}
