package gomu

import (
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// TestRun_AForcedComparisonThatLeavesANameUnusedIsNotViable checks that a
// comparison replaced by false is rejected where its operand or import is then
// unused, although the switched build, which keeps both, compiles.
func TestRun_AForcedComparisonThatLeavesANameUnusedIsNotViable(t *testing.T) {
	project := agentProject(t)
	writeProjectFile(t, project, "limit/limit.go", `package limit

import "math"

// Below reports whether v is under max.
func Below(v, max int) bool {
	limit := max

	ok := v < limit

	return ok
}

// Huge reports whether x is beyond float32.
func Huge(x float64) bool {
	ok := x > math.MaxFloat32

	return ok
}
`)

	run := runProject(t, project, &RunOptions{})
	if run.err != nil {
		t.Fatalf("run: %v\n%s", run.err, run.output)
	}

	seen := 0

	for _, r := range run.summary.Results {
		if r.Mutant.Type != typeConditional || r.Mutant.Mutated != "false" {
			continue
		}

		seen++

		if r.Status != mutation.StatusNotViable {
			t.Errorf("%s in %s = %s, want NOT_VIABLE", r.Mutant.Description, r.Mutant.Function, r.Status)
		}
	}

	if seen != 2 {
		t.Errorf("%d comparisons replaced by false, want 2", seen)
	}
}
