package execution

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

const stepSrc = `package m

var primed bool

// Step gets to its sum only once it is primed.
func Step(x int) int {
	if primed {
		return x + 1
	}

	return x
}

func Plain(x int) int { return x + 2 }
`

const stepTest = `package m

import "testing"

func TestPrime(t *testing.T) { primed = true }

// TestStep passes alone, where it gets no further than the condition.
func TestStep(t *testing.T) {
	if got := Step(1); primed && got != 2 {
		t.Fatal(got)
	}
}

// TestPlain reaches Plain and checks nothing.
func TestPlain(t *testing.T) { Plain(0) }
`

const lazySrc = `package m

var primed bool

func Unchecked(x int) int { return x + 3 }

func Checked(x int) int { return x + 4 }
`

// TestLazy goes by the variables gomu sets, so that what a test that is slow to
// record, or lazy to set itself up, does at random happens here every time: it
// fails when recorded after TestPrime, and, with a mutant on, when run without
// it.
const lazyTest = `package m

import (
	"os"
	"strings"
	"testing"
)

func TestPrime(t *testing.T) { primed = true }

func TestLazy(t *testing.T) {
	active := strings.Split(os.Getenv("GOMU_ACTIVE"), ":")
	mutated := len(active) > 1 && active[1] != "0"

	if primed && os.Getenv("GOMU_RECORD") != "" || !primed && mutated {
		t.Fatal("TestLazy")
	}

	Unchecked(0)

	if Checked(0) != 4 {
		t.Fatal("Checked")
	}
}
`

// TestSlow fails only when recorded after TestPrime, as one that is too slow
// with all that goes with it.
const slowTest = `package m

import (
	"os"
	"testing"
)

func TestPrime(t *testing.T) { primed = true }

func TestSlow(t *testing.T) {
	if primed && os.Getenv("GOMU_RECORD") != "" {
		t.Fatal("TestSlow")
	}

	Unchecked(0)

	if Checked(0) != 4 {
		t.Fatal("Checked")
	}
}
`

// TestSelection_ConfirmsKillsOfATestThatFailedInTheRecordingOfAll shows that a
// test which failed while every test was recorded together is not trusted when
// only some of them run: each mutant it kills is run against every test, which
// is one more process for a kill and none for a survivor.
func TestSelection_ConfirmsKillsOfATestThatFailedInTheRecordingOfAll(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name, test, where string
		status            mutation.Status
		processes         int
	}{
		// The kill by TestLazy run alone says nothing about the mutant.
		{"a false kill", lazyTest, "func Unchecked", mutation.StatusSurvived, 2},
		{"a kill", slowTest, "func Checked", mutation.StatusKilled, 2},
		{"a survivor", slowTest, "func Unchecked", mutation.StatusSurvived, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			bc, mutants := module(t, map[string]string{"a.go": lazySrc, "a_test.go": c.test}, "a.go")
			i := mutantAt(t, mutants, lazySrc, c.where, "+", "-")
			results, e, _ := selectionRun(t, bc, mutants[i:i+1], true)

			stats := e.Stats()
			if results[0].Status != c.status || stats.Phases[PhaseMutants].Processes != c.processes {
				t.Errorf("%s after %d mutant processes, want %s after %d",
					results[0].Status, stats.Phases[PhaseMutants].Processes, c.status, c.processes)
			}

			if stats.RecordedEach != 1 {
				t.Errorf("the tests were not recorded one by one: %+v", stats)
			}
		})
	}
}

// TestSelection_RunsEverythingForAMutantTheChosenTestsDoNotReach shows that a
// test is not believed to have run a mutant it was recorded passing after
// another test: left alive without getting there, the mutant is run against
// every test.
func TestSelection_RunsEverythingForAMutantTheChosenTestsDoNotReach(t *testing.T) {
	t.Parallel()

	bc, mutants := module(t, map[string]string{"a.go": stepSrc, "a_test.go": stepTest}, "a.go")

	i := mutantAt(t, mutants, stepSrc, "return x + 1", "+", "-")
	// With the functions recorded, to see what is stored with the verdict.
	dir := filepath.Dir(mutants[i].FilePath)
	e := engineFor(t, bc, ModeSchemata)
	e.SetTestSelection(true)
	e.SetTracked(map[string][]string{dir: {filepath.Join(dir, "a_test.go")}})

	results, err := e.RunAll(context.Background(), mutants[i:i+1], 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	got := results[0]
	if got.Status != mutation.StatusKilled || got.KilledBy != "TestStep" || !slices.Equal(got.CoveredBy, []string{"TestStep"}) {
		t.Errorf("%s killed by %q, covered by %v; want KILLED by TestStep, which covers it", got.Status, got.KilledBy, got.CoveredBy)
	}

	if !slices.ContainsFunc(got.Functions, func(key string) bool { return strings.HasSuffix(key, "Plain") }) {
		t.Errorf("functions = %v; the verdict of every test depends on all of them", got.Functions)
	}

	if stats := e.Stats(); stats.Phases[PhaseMutants].Processes != 2 {
		t.Errorf("%d mutant processes, want the chosen test and then every test", stats.Phases[PhaseMutants].Processes)
	}

	// A survivor that the chosen test does reach takes that one run.
	i = mutantAt(t, mutants, stepSrc, "func Plain", "+", "-")
	results, e, _ = selectionRun(t, bc, mutants[i:i+1], true)

	if stats := e.Stats(); results[0].Status != mutation.StatusSurvived || stats.Phases[PhaseMutants].Processes != 1 {
		t.Errorf("%s after %d mutant processes, want SURVIVED after 1", results[0].Status, stats.Phases[PhaseMutants].Processes)
	}
}
