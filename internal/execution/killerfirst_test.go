package execution

import (
	"context"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// killerFirstRun runs mutants with the killers an earlier run stored for them.
func killerFirstRun(t *testing.T, bc *analysis.BuildContext, mutants []mutation.Mutant, killers map[string]string) ([]mutation.Result, *Engine) {
	t.Helper()

	e := engineFor(t, bc, ModeSchemata)
	e.SetPriorKillers(killers)

	results, err := e.RunAll(context.Background(), mutants, 2, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	return results, e
}

// TestKillerFirst_AStoredKillerThatStillKillsDecidesAlone checks that the test
// that killed a mutant before is the one run first, and that when it kills the
// mutant again no other test runs.
func TestKillerFirst_AStoredKillerThatStillKillsDecidesAlone(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": sharedSrc, "a_test.go": sharedTest}, "a.go")

	i := mutantAt(t, mutants, sharedSrc, "func Dbl", "+", "-")
	m := mutants[i]

	// Without a stored killer TestSecond is the first of the two to fail.
	results, e := killerFirstRun(t, bc, []mutation.Mutant{m}, map[string]string{m.ID: "TestFirst"})

	got := results[0]
	if got.Status != mutation.StatusKilled || got.KilledBy != "TestFirst" {
		t.Fatalf("status %s killed by %q, want KILLED by TestFirst", got.Status, got.KilledBy)
	}

	if !sameSet(got.CoveredBy, []string{"TestFirst", "TestSecond"}) {
		t.Errorf("covered by %v", got.CoveredBy)
	}

	if n := e.Stats().Phases[PhaseMutants].Processes; n != 1 {
		t.Errorf("%d test processes ran with the mutant on, want 1", n)
	}

	if n := e.Stats().KillerFirst; n != 1 {
		t.Errorf("KillerFirst = %d, want 1", n)
	}
}

const halfSrc = `package m

func Half(x int) int { return x / 2 }
`

const halfTest = `package m

import "testing"

func TestHalfEven(t *testing.T) {
	if Half(4) != 2 {
		t.Fatal("Half(4)")
	}
}

func TestHalfZero(t *testing.T) {
	if Half(0) != 0 {
		t.Fatal("Half(0)")
	}
}
`

// TestKillerFirst_AStoredKillerThatNoLongerKillsFallsBack checks that a killer
// that lets the mutant through does not decide: the selected tests run and the
// one that kills it now is named.
func TestKillerFirst_AStoredKillerThatNoLongerKillsFallsBack(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": halfSrc, "a_test.go": halfTest}, "a.go")

	i := mutantAt(t, mutants, halfSrc, "func Half", "/", "*")
	m := mutants[i]

	results, e := killerFirstRun(t, bc, []mutation.Mutant{m}, map[string]string{m.ID: "TestHalfZero"})

	got := results[0]
	if got.Status != mutation.StatusKilled || got.KilledBy != "TestHalfEven" {
		t.Fatalf("status %s killed by %q, want KILLED by TestHalfEven", got.Status, got.KilledBy)
	}

	if n := e.Stats().KillerFirst; n != 0 {
		t.Errorf("KillerFirst = %d, want 0: the stored killer did not kill", n)
	}
}

// TestKillerFirst_AKillerThatDoesNotReachTheMutantIsIgnored checks that a
// stored killer which is not among the tests that run the mutant's code is not
// run for it.
func TestKillerFirst_AKillerThatDoesNotReachTheMutantIsIgnored(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": sharedSrc, "a_test.go": sharedTest}, "a.go")

	i := mutantAt(t, mutants, sharedSrc, "func Dbl", "+", "-")
	m := mutants[i]

	results, e := killerFirstRun(t, bc, []mutation.Mutant{m}, map[string]string{m.ID: "TestOther"})

	if got := results[0]; got.Status != mutation.StatusKilled || got.KilledBy != "TestSecond" {
		t.Fatalf("status %s killed by %q, want KILLED by TestSecond", got.Status, got.KilledBy)
	}

	if n := e.Stats().KillerFirst; n != 0 {
		t.Errorf("KillerFirst = %d, want 0", n)
	}
}
