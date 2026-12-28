package gomu

import (
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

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
