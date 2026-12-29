package execution

import (
	"slices"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestRunAll_UsesStateLeftByATestThatDoesNotReachTheMutant(t *testing.T) {
	t.Parallel()

	const src = `package m

var state = 0

func Acceptable() bool { return state >= 0 }
`

	const tests = `package m

import "testing"

func TestA(t *testing.T) { state = 1 }

func TestB(t *testing.T) {
	if !Acceptable() {
		t.Fatal("state was rejected")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": src, "a_test.go": tests}, "a.go")
	m := mutantAt(t, mutants, src, "func Acceptable", ">=", ">")

	for _, tt := range []struct {
		name string
		mode Mode
		args []string
		want mutation.Status
	}{
		{name: "overlay whole package", mode: ModeOverlay, want: mutation.StatusSurvived},
		{name: "overlay TestB only", mode: ModeOverlay, args: []string{"-run=^TestB$"}, want: mutation.StatusKilled},
		{name: "schemata whole package", mode: ModeSchemata, want: mutation.StatusSurvived},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := engineFor(t, bc, tt.mode, tt.args...)

			results, err := e.RunAll(t.Context(), mutants[m:m+1], 1, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			got := results[0]
			if got.Status != tt.want || got.Engine != string(tt.mode) {
				t.Fatalf("got %s in %s, want %s in %s\n%s", got.Status, got.Engine, tt.want, tt.mode, got.Output)
			}

			if tt.mode == ModeSchemata && (!slices.Equal(got.CoveredBy, []string{"TestB"}) ||
				e.Stats().Phases[PhaseMutants].Processes != 1) {
				t.Errorf("coverage %v, stats %+v; want TestB covering the mutant and one suite run", got.CoveredBy, e.Stats())
			}
		})
	}
}

func TestRunAll_ReachesCodeOnlyAfterAnEarlierTestRuns(t *testing.T) {
	t.Parallel()

	const src = `package m

var primed bool

func Step(x int) int {
	if primed {
		return x + 1
	}
	return x
}
`

	const tests = `package m

import "testing"

func TestPrime(t *testing.T) { primed = true }

func TestStep(t *testing.T) {
	if got := Step(1); primed && got != 2 {
		t.Fatal(got)
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": src, "a_test.go": tests}, "a.go")
	i := mutantAt(t, mutants, src, "return x + 1", "+", "-")
	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(t.Context(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	got := results[0]
	if got.Status != mutation.StatusKilled || got.KilledBy != "TestStep" ||
		!slices.Equal(got.CoveredBy, []string{"TestStep"}) {
		t.Errorf("%s killed by %q, covered by %v; want KILLED by TestStep, which covers it", got.Status, got.KilledBy, got.CoveredBy)
	}
}

func TestRunAll_RespectsTheTestMainsExitStatusWithoutFailFast(t *testing.T) {
	t.Parallel()

	const tests = `package m

import (
	"os"
	"testing"
)

var finalized bool

func TestMain(m *testing.M) {
	code := m.Run()
	if finalized {
		os.Exit(0)
	}
	os.Exit(code)
}

func TestLess(t *testing.T) {
	if Less(2, 2) {
		t.Fatal("Less(2, 2)")
	}
}

func TestFinalize(t *testing.T) { finalized = true }
`

	bc, mutants := module(t, map[string]string{"a.go": valuesSrc, "a_test.go": tests}, "a.go")
	i := mutantAt(t, mutants, valuesSrc, "func Less", "<", "<=")

	for _, tt := range []struct {
		name string
		mode Mode
		args []string
		want mutation.Status
	}{
		{name: "overlay", mode: ModeOverlay, args: []string{"-failfast=false"}, want: mutation.StatusSurvived},
		{name: "schemata", mode: ModeSchemata, want: mutation.StatusSurvived},
		{name: "explicit failfast", mode: ModeSchemata, args: []string{"-failfast"}, want: mutation.StatusKilled},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := engineFor(t, bc, tt.mode, tt.args...)

			results, err := e.RunAll(t.Context(), mutants[i:i+1], 1, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			if got := results[0]; got.Status != tt.want || got.Engine != string(tt.mode) {
				t.Errorf("got %s in %s, want %s in %s\n%s", got.Status, got.Engine, tt.want, tt.mode, got.Output)
			}
		})
	}
}
