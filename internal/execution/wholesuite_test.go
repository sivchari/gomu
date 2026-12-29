package execution

import (
	"context"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// lockSrc and lockTest have a mutant that keeps a lock: the test that passes its
// line never takes it for writing, the one that does passes another line.
const lockSrc = `package m

import "sync"

var (
	mu    sync.RWMutex
	names = map[string]bool{}
)

func Register(name string) {
	mu.Lock()
	defer mu.Unlock()

	names[name] = true
}

func Has(name string) bool {
	mu.RLock()
	defer mu.RUnlock()

	return names[name]
}
`

const lockTest = `package m

import "testing"

func TestHas(t *testing.T) {
	if Has("a") {
		t.Fatal("Has")
	}
}

func TestRegister(t *testing.T) { Register("b") }
`

// registrySrc and registryTest have lines that TestAnnotate passes only where
// TestRegister ran before it, and a subtest written by a helper.
const registrySrc = `package m

var registry = map[string][]string{}

func Register(name string) {
	if name != "" {
		registry[name] = nil
	}
}

func Annotate() int {
	n := 0

	for name := range registry {
		if registry[name] == nil {
			registry[name] = []string{}
			n++
		}
	}

	return n
}
`

const registryTest = `package m

import "testing"

//go:noinline
func check(t *testing.T, f func()) { t.Run("case", func(t *testing.T) { f() }) }

func TestRegister(t *testing.T) { check(t, func() { Register("a") }) }

func TestAnnotate(t *testing.T) {
	want := len(registry)
	if got := Annotate(); got != want {
		t.Fatalf("Annotate() = %d, want %d", got, want)
	}
}
`

// TestRunAll_SurvivesOnlyWhereEveryTestPasses checks packages with a mutant
// that the tests passing its line leave alive and the tests of the package as a
// whole do not.
func TestRunAll_SurvivesOnlyWhereEveryTestPasses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, src, test string
		// line, original and mutated name one such mutant.
		line, original, mutated string
	}{
		{"a lock another test waits for", lockSrc, lockTest, "defer mu.RUnlock()", "defer mu.RUnlock()", "<removed>"},
		{"a line passed only in company", registrySrc, registryTest, "if registry[name] == nil", "{...}", "{}"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{"a.go": c.src, "a_test.go": c.test}
			bc, mutants := module(t, files, "a.go")
			i := mutantAt(t, mutants, c.src, c.line, c.original, c.mutated)
			e := engineFor(t, bc, ModeSchemata)

			results, err := e.RunAll(t.Context(), mutants[i:i+1], 1, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			if got := results[0].Status; got != mutation.StatusKilled && got != mutation.StatusTimedOut {
				t.Errorf("every test: %s, want the mutant caught", got)
			}
		})
	}
}

// TestRunAll_CoverageIncludesUnnamedSubtests checks that an unnamed hit does
// not invalidate coverage of the other sites.
func TestRunAll_CoverageIncludesUnnamedSubtests(t *testing.T) {
	t.Parallel()

	const src = registrySrc + "\nfunc Unused(x int) int { return x + 1 }\n"

	bc, mutants := module(t, map[string]string{"a.go": src, "a_test.go": registryTest}, "a.go")
	i := mutantAt(t, mutants, src, "func Unused", "+", "-")

	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	if stats := e.Stats(); results[0].Status != mutation.StatusNotCovered || len(results[0].CoveredBy) != 0 ||
		stats.Phases[PhaseRecord].Processes != 1 || stats.Phases[PhaseMutants].Processes != 0 {
		t.Errorf("status %s covered by %v, stats %+v; want NOT_COVERED from one complete recording",
			results[0].Status, results[0].CoveredBy, stats)
	}
}
