//go:build unix

package execution

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestRunSelected_AMutantThatNeverDiffersSurvivesWithoutARun(t *testing.T) {
	t.Parallel()

	f := newFakeRun(t, `exit 1`)
	f.plan.sel = selectionOf(0, time.Millisecond)
	f.plan.unchanged = map[int]bool{1: true}
	f.r.mutants[0] = mutation.Mutant{ID: "m"}

	got := f.r.runSelected(f.g, f.plan, 0, 1, 1)

	if got.Status != mutation.StatusSurvived || got.Mutant.ID != "m" || got.Engine != string(ModeSchemata) ||
		!slices.Equal(got.CoveredBy, []string{"Test0"}) {
		t.Errorf("verdict = %+v, want a survivor of the test that reaches it", got)
	}

	if n := f.e.Stats().Unchanged; n != 1 {
		t.Errorf("Unchanged = %d, want 1", n)
	}

	if runs := len(f.runs(t, "baseline")) + len(f.runs(t, "copy")); runs != 0 {
		t.Errorf("%d processes ran, want none", runs)
	}
}

func TestTogether_NotesWhichMutantsNeverDiffered(t *testing.T) {
	t.Parallel()

	f := newFakeRun(t, `if [ $phase = record ]; then echo "1 D 2" >>"${GOMU_RECORD#*:}"; echo '--- PASS: TestA (0.00s)'; fi`)
	f.plan.rewritten.Compared = map[int]bool{1: true, 2: true}

	rc := &recorder{r: f.r, g: f.g, plan: f.plan}
	if sel, reason := rc.together([]string{storedKiller}); sel == nil {
		t.Fatalf("together() gave no selection: %s", reason)
	}

	if want := map[int]bool{1: true}; !maps.Equal(f.plan.unchanged, want) {
		t.Errorf("unchanged = %v, want %v", f.plan.unchanged, want)
	}
}
