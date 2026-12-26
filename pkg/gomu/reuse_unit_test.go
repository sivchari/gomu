package gomu

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// TestPlanReuse_WhichPackagesNeedNotRunTheirTests has a package of three
// mutants, of which those without an entry that still holds run again. Its
// tests need not run only where their killers can stand for them.
func TestPlanReuse_WhichPackagesNeedNotRunTheirTests(t *testing.T) {
	root := unitModule(t)
	engine := unitEngine(t, &RunOptions{})
	mutants := numbered(root, "p/a.go", 3)
	hash := engine.planReuse(mutants, &RunOptions{}, root, root).packages[0].inputs.Whole

	holds := func(status mutation.Status) results.Entry {
		return results.Entry{Status: status, InputHash: hash}
	}
	outdated := func(status mutation.Status, killer string, took time.Duration) results.Entry {
		return results.Entry{Status: status, KilledBy: killer, DurationMs: took.Milliseconds(), InputHash: "outdated"}
	}
	killed := holds(mutation.StatusKilled)
	again := outdated(mutation.StatusKilled, "TestA", time.Millisecond)

	type planCase struct {
		// entries are what is stored for the mutants, in order.
		entries []results.Entry
		// killers are the mutants that run with the test that killed them.
		killers []int
		need    bool // the tests need not run
	}

	tests := map[string]planCase{
		"every verdict holds":   {entries: []results.Entry{killed, killed, killed}},
		"every survivor holds":  {entries: []results.Entry{holds(mutation.StatusSurvived), holds(mutation.StatusSurvived), holds(mutation.StatusSurvived)}},
		"one mutant runs again": {entries: []results.Entry{killed, killed, again}, killers: []int{2}, need: true},
		"one mutant is new":     {entries: []results.Entry{killed, again}, killers: []int{1}, need: true},
		"killers as slow as may be": {
			entries: []results.Entry{killed, outdated(mutation.StatusKilled, "TestA", 2500*time.Millisecond), outdated(mutation.StatusKilled, "TestB", 2500*time.Millisecond)},
			killers: []int{1, 2}, need: true,
		},
		"killers too slow together": {
			entries: []results.Entry{killed, outdated(mutation.StatusKilled, "TestA", 2501*time.Millisecond), outdated(mutation.StatusKilled, "TestB", 2500*time.Millisecond)},
			killers: []int{1, 2},
		},
		"only what a killer did is timed": {
			entries: []results.Entry{outdated(mutation.StatusSurvived, "TestA", time.Hour), outdated(mutation.StatusKilled, "", time.Hour), again},
			killers: []int{2}, need: true,
		},
	}

	// A verdict that says no test failed or finished holds only while the
	// tests pass.
	for status, need := range map[mutation.Status]bool{
		mutation.StatusKilled:     true,
		mutation.StatusNotViable:  true,
		mutation.StatusSurvived:   false,
		mutation.StatusTimedOut:   false,
		mutation.StatusNotCovered: false,
	} {
		tests["beside one that holds: "+string(status)] = planCase{
			entries: []results.Entry{holds(status), again, again}, killers: []int{1, 2}, need: need,
		}
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			store, err := results.Open(filepath.Join(t.TempDir(), results.FileName))
			if err != nil {
				t.Fatal(err)
			}

			for i := range tt.entries {
				tt.entries[i].ID = mutants[i].ID
			}

			// Cases share entries, and Put keeps what it is given.
			store.Put(slices.Clone(tt.entries))
			engine.store = store

			plan := engine.planReuse(mutants, &RunOptions{}, root, root)

			killers := map[string]string{}
			for _, i := range tt.killers {
				killers[mutants[i].ID] = tt.entries[i].KilledBy
			}

			if !maps.Equal(plan.killers, killers) {
				t.Errorf("killers = %v, want %v", plan.killers, killers)
			}

			var want []string
			if tt.need {
				want = []string{filepath.Join(root, "p")}
			}

			if got := plan.baselineOptional(); !slices.Equal(got, want) {
				t.Errorf("baselineOptional() = %v, want %v", got, want)
			}
		})
	}
}

func TestGroupDigits(t *testing.T) {
	for n, want := range map[int]string{0: "0", 7: "7", 999: "999", 1000: "1,000", 3731: "3,731", 1234567: "1,234,567"} {
		if got := groupDigits(n); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestReuseSummary(t *testing.T) {
	want := "Reused 3,731 of 3,965 results from the last run; --fresh reruns them"
	if got := reuseSummary(3731, 3965); got != want {
		t.Errorf("reuseSummary = %q, want %q", got, want)
	}
}

func TestNoFilesMessage(t *testing.T) {
	if got := noFilesMessage(&RunOptions{}); got != "No files to mutate" {
		t.Errorf("message without incremental = %q", got)
	}

	for opts, want := range map[*RunOptions]string{
		{Incremental: true, BaseBranch: "main"}:                  "main",
		{Incremental: true, BaseBranch: "main", BaseSHA: "abc1"}: "abc1",
	} {
		got := noFilesMessage(opts)
		if !strings.Contains(got, want) || !strings.Contains(got, "--incremental=false") {
			t.Errorf("message = %q, want one naming %q and the flag to run all files", got, want)
		}
	}
}

func sampleInputs() *analysis.PackageInputs {
	return &analysis.PackageInputs{
		Global: "g", Whole: "w", Tests: "t",
		Funcs: map[string]string{"A": "a", "B": "b", "TestA": "ta"},
	}
}

func TestReusable(t *testing.T) {
	function := func(status mutation.Status, mutate func(*results.Entry)) results.Entry {
		e := results.Entry{
			Status: status, Scope: results.ScopeFunction, InputHash: "g", Tests: "t",
			Functions: map[string]string{"A": "a", "TestA": "ta"},
		}
		if mutate != nil {
			mutate(&e)
		}

		return e
	}

	for name, c := range map[string]struct {
		entry results.Entry
		want  bool
	}{
		"package: unchanged":            {results.Entry{Status: mutation.StatusKilled, InputHash: "w"}, true},
		"package: changed":              {results.Entry{Status: mutation.StatusKilled, InputHash: "x"}, false},
		"package: the global hash":      {results.Entry{Status: mutation.StatusKilled, InputHash: "g"}, false},
		"an error is never":             {function(mutation.StatusError, nil), false},
		"killed: unchanged":             {function(mutation.StatusKilled, nil), true},
		"killed: global changed":        {function(mutation.StatusKilled, func(e *results.Entry) { e.InputHash = "x" }), false},
		"killed: a function changed":    {function(mutation.StatusKilled, func(e *results.Entry) { e.Functions["A"] = "x" }), false},
		"killed: a function gone":       {function(mutation.StatusKilled, func(e *results.Entry) { e.Functions["Gone"] = "x" }), false},
		"killed: the killer changed":    {function(mutation.StatusKilled, func(e *results.Entry) { e.Functions["TestA"] = "x" }), false},
		"killed: a test was added":      {function(mutation.StatusKilled, func(e *results.Entry) { e.Tests = "x" }), true},
		"timed out: a test was added":   {function(mutation.StatusTimedOut, func(e *results.Entry) { e.Tests = "x" }), true},
		"survived: unchanged":           {function(mutation.StatusSurvived, nil), true},
		"survived: a test was added":    {function(mutation.StatusSurvived, func(e *results.Entry) { e.Tests = "x" }), false},
		"not covered: a test was added": {function(mutation.StatusNotCovered, func(e *results.Entry) { e.Tests = "x" }), false},
		"not viable: a test was added":  {function(mutation.StatusNotViable, func(e *results.Entry) { e.Tests = "x" }), true},
		"no function at all":            {function(mutation.StatusKilled, func(e *results.Entry) { e.Functions = nil }), true},
		// A changed hash may sort before the current one as well as after it.
		"killed: global changed, sorting first":        {function(mutation.StatusKilled, func(e *results.Entry) { e.InputHash = "0" }), false},
		"killed: a function changed, sorting first":    {function(mutation.StatusKilled, func(e *results.Entry) { e.Functions["A"] = "0" }), false},
		"survived: a test was added, sorting first":    {function(mutation.StatusSurvived, func(e *results.Entry) { e.Tests = "0" }), false},
		"not covered: a test was added, sorting first": {function(mutation.StatusNotCovered, func(e *results.Entry) { e.Tests = "0" }), false},
	} {
		if got := reusable(c.entry, sampleInputs()); got != c.want {
			t.Errorf("%s: reusable = %v, want %v", name, got, c.want)
		}
	}
}

func TestNewEntry_FollowsFunctionsOnlyWhenTheyAreKnown(t *testing.T) {
	result := func(status mutation.Status, function string, functions []string) mutation.Result {
		return mutation.Result{Mutant: mutation.Mutant{ID: "x", Function: function}, Status: status, Functions: functions}
	}

	in := sampleInputs()

	got := newEntry("/mod", result(mutation.StatusKilled, "A", []string{"A", "TestA"}), in)
	if got.Scope != results.ScopeFunction || got.InputHash != "g" || got.Tests != "t" || got.Functions["A"] != "a" || got.Functions["TestA"] != "ta" || got.Function != "A" {
		t.Errorf("a verdict that follows functions: %+v", got)
	}

	got = newEntry("/mod", result(mutation.StatusKilled, "A", nil), in)
	if got.Scope != results.ScopePackage || got.InputHash != "w" || got.Functions != nil || got.Tests != "" {
		t.Errorf("a verdict of the whole package: %+v", got)
	}

	got = newEntry("/mod", result(mutation.StatusSurvived, "", []string{}), in)
	if got.Scope != results.ScopeFunction || len(got.Functions) != 0 || got.InputHash != "g" {
		t.Errorf("a verdict that depends on no function: %+v", got)
	}

	got = newEntry("/mod", result(mutation.StatusKilled, "A", []string{"A", "Renamed"}), in)
	if got.Scope != results.ScopePackage || got.InputHash != "w" {
		t.Errorf("a function the hashes do not know: %+v", got)
	}

	// A mutant that does not compile depends on its own function, whatever the
	// tests entered.
	got = newEntry("/mod", result(mutation.StatusNotViable, "B", nil), in)
	if got.Scope != results.ScopeFunction || len(got.Functions) != 1 || got.Functions["B"] != "b" {
		t.Errorf("a mutant that does not compile: %+v", got)
	}

	got = newEntry("/mod", result(mutation.StatusNotViable, "", nil), in)
	if got.Scope != results.ScopeFunction || len(got.Functions) != 0 {
		t.Errorf("a mutant that does not compile, outside any function: %+v", got)
	}
}
