package execution

import (
	"maps"
	"slices"
	"strconv"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// storedKiller is the test that killed the mutants in an earlier run.
const storedKiller = "TestA"

// aloneState is what mayKillAlone decides from.
type aloneState struct {
	r      *run
	g      *pkgRun
	plan   *builtPlan
	viable []int
}

// mayAlone returns a package of n mutants, all switched and each with its
// killer, whose tests need not run.
func mayAlone(n int) *aloneState {
	e := &Engine{priorKillers: map[string]string{}}
	e.SetBaselineOptional([]string{"dir"})

	s := &aloneState{
		r:    &run{e: e, selecting: true, mutants: make([]mutation.Mutant, n)},
		g:    &pkgRun{dir: "dir", members: make([]int, n)},
		plan: &builtPlan{ids: map[int]int{}},
	}

	for k := range n {
		id := strconv.Itoa(k)
		s.r.mutants[k].ID, e.priorKillers[id] = id, storedKiller
		s.g.members[k], s.plan.ids[k] = k, k+1
		s.viable = append(s.viable, k)
	}

	return s
}

// TestMayKillAlone_EveryReasonAgainstIsEnough also pairs reasons, since two of
// them must not cancel each other out.
func TestMayKillAlone_EveryReasonAgainstIsEnough(t *testing.T) {
	t.Parallel()

	reasons := map[string]func(s *aloneState){
		"tests not selected":     func(s *aloneState) { s.r.selecting = false },
		"verified":               func(s *aloneState) { s.r.e.verify = 1 },
		"tests run as a whole":   func(s *aloneState) { s.r.e.SetBaselineOptional(nil) },
		"not built":              func(s *aloneState) { s.plan = nil },
		"no test":                func(s *aloneState) { s.plan.noTests = true },
		"no mutant":              func(s *aloneState) { s.viable = nil },
		"isolation decided":      func(s *aloneState) { s.r.e.setIsolation("dir", &isolation{}) },
		"one built on its own":   func(s *aloneState) { delete(s.plan.ids, 2) },
		"one without its killer": func(s *aloneState) { delete(s.r.e.priorKillers, "2") },
		"too many mutants":       func(s *aloneState) { *s = *mayAlone(maxTrialMutants + 1) },
	}

	cases := [][]string{
		{"tests not selected", "tests run as a whole"},
		{"verified", "tests run as a whole"},
		// "too many mutants" comes first: it replaces the whole state.
		{"too many mutants", "tests run as a whole"},
		{"tests run as a whole", "isolation decided"},
		{"tests not selected", "verified"},
		{"tests not selected", "not built"},
		{"tests not selected", "no test"},
		{"tests not selected", "no mutant"},
		{"one built on its own", "one without its killer"},
	}
	for _, name := range slices.Sorted(maps.Keys(reasons)) {
		cases = append(cases, []string{name})
	}

	for _, names := range cases {
		s := mayAlone(3)
		for _, name := range names {
			reasons[name](s)
		}

		if s.r.mayKillAlone(s.g, s.plan, s.viable) {
			t.Errorf("%q: the mutants may be decided by their killers alone", names)
		}
	}

	for _, n := range []int{1, maxTrialMutants} {
		if s := mayAlone(n); !s.r.mayKillAlone(s.g, s.plan, s.viable) {
			t.Errorf("%d mutants, each with its killer: not tried alone", n)
		}
	}
}

func TestPassedTest_OnlyThePassLineOfThatTest(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		output string
		want   bool
	}{
		"first line":             {output: "--- PASS: TestA (0.00s)\nPASS\n", want: true},
		"after other output":     {output: "=== RUN   TestA\n--- PASS: TestA (0.00s)\n", want: true},
		"skipped":                {output: "--- SKIP: TestA (0.00s)\n"},
		"failed":                 {output: "--- FAIL: TestA (0.00s)\n"},
		"a longer name":          {output: "--- PASS: TestAB (0.00s)\n"},
		"logged in another line": {output: "    a_test.go:1: --- PASS: TestA (0.00s)\n"},
		"no output":              {},
	}

	for name, tt := range tests {
		if got := passedTest(tt.output, "TestA"); got != tt.want {
			t.Errorf("%s: passedTest = %v, want %v", name, got, tt.want)
		}
	}
}
