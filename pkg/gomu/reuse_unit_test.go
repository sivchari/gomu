package gomu

import (
	"slices"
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
		"package: unchanged":              {results.Entry{Status: mutation.StatusKilled, InputHash: "w"}, true},
		"package: changed":                {results.Entry{Status: mutation.StatusKilled, InputHash: "x"}, false},
		"package: the global hash":        {results.Entry{Status: mutation.StatusKilled, InputHash: "g"}, false},
		"an error is never":               {function(mutation.StatusError, nil), false},
		"killed: old function scope":      {function(mutation.StatusKilled, nil), false},
		"timed out: old function scope":   {function(mutation.StatusTimedOut, nil), false},
		"survived: old function scope":    {function(mutation.StatusSurvived, nil), false},
		"not covered: unchanged":          {function(mutation.StatusNotCovered, nil), true},
		"not covered: global changed":     {function(mutation.StatusNotCovered, func(e *results.Entry) { e.InputHash = "x" }), false},
		"not covered: a function changed": {function(mutation.StatusNotCovered, func(e *results.Entry) { e.Functions["A"] = "x" }), false},
		"not covered: a function gone":    {function(mutation.StatusNotCovered, func(e *results.Entry) { e.Functions["Gone"] = "x" }), false},
		"not covered: a test was added":   {function(mutation.StatusNotCovered, func(e *results.Entry) { e.Tests = "x" }), false},
		"not viable: a test was added":    {function(mutation.StatusNotViable, func(e *results.Entry) { e.Tests = "x" }), true},
		"no function at all":              {function(mutation.StatusNotCovered, func(e *results.Entry) { e.Functions = nil }), true},
		// A changed hash may sort before the current one as well as after it.
		"not covered: global changed, sorting first":     {function(mutation.StatusNotCovered, func(e *results.Entry) { e.InputHash = "0" }), false},
		"not covered: a function changed, sorting first": {function(mutation.StatusNotCovered, func(e *results.Entry) { e.Functions["A"] = "0" }), false},
		"not covered: a test was added, sorting first":   {function(mutation.StatusNotCovered, func(e *results.Entry) { e.Tests = "0" }), false},
	} {
		if got := reusable(c.entry, sampleInputs()); got != c.want {
			t.Errorf("%s: reusable = %v, want %v", name, got, c.want)
		}
	}
}

func TestReusable_FunctionNames(t *testing.T) {
	entry := newEntry("/mod", mutation.Result{
		Status:    mutation.StatusNotCovered,
		Functions: []string{"TestA", "A", "A"},
	}, sampleInputs())

	for name, tc := range map[string]struct {
		change func(*analysis.PackageInputs)
		want   bool
	}{
		"unrelated function": {func(in *analysis.PackageInputs) { in.Funcs["B"] = "x" }, true},
		"changed dependency": {func(in *analysis.PackageInputs) { in.Funcs["A"] = "x" }, false},
		"missing dependency": {func(in *analysis.PackageInputs) { delete(in.Funcs, "A") }, false},
		"changed tests":      {func(in *analysis.PackageInputs) { in.Tests = "x" }, false},
		"changed globals":    {func(in *analysis.PackageInputs) { in.Global = "x" }, false},
	} {
		in := sampleInputs()
		tc.change(in)

		if got := reusable(entry, in); got != tc.want {
			t.Errorf("%s: reusable = %v, want %v", name, got, tc.want)
		}
	}

	// A reader that predates FunctionNames may drop the list on save.
	entry.FunctionNames = nil
	if reusable(entry, sampleInputs()) {
		t.Error("reused a verdict that lost its dependencies")
	}
}

func TestNewEntry_StoresDependenciesOfTheVerdict(t *testing.T) {
	result := func(status mutation.Status, function string, functions []string) mutation.Result {
		return mutation.Result{Mutant: mutation.Mutant{ID: "x", Function: function}, Status: status, Functions: functions}
	}

	in := sampleInputs()

	for _, status := range []mutation.Status{mutation.StatusKilled, mutation.StatusSurvived, mutation.StatusTimedOut} {
		got := newEntry("/mod", result(status, "A", []string{"A", "TestA"}), in)
		if got.Scope != results.ScopePackage || got.InputHash != "w" || got.Functions != nil || got.Tests != "" {
			t.Errorf("%s depends on the whole package: %+v", status, got)
		}
	}

	got := newEntry("/mod", result(mutation.StatusNotCovered, "A", []string{"TestA", "A", "TestA"}), in)
	if got.Scope != results.ScopeFunction || !strings.HasPrefix(got.InputHash, "fn1:") || got.Tests != "t" || got.Function != "A" ||
		!slices.Equal(got.FunctionNames, []string{"A", "TestA"}) || got.Functions != nil || !reusable(got, in) {
		t.Errorf("a verdict that follows functions: %+v", got)
	}

	got = newEntry("/mod", result(mutation.StatusNotCovered, "A", nil), in)
	if got.Scope != results.ScopePackage || got.InputHash != "w" || got.Functions != nil || got.Tests != "" {
		t.Errorf("a verdict of the whole package: %+v", got)
	}

	got = newEntry("/mod", result(mutation.StatusNotCovered, "", []string{}), in)
	if got.Scope != results.ScopeFunction || len(got.Functions) != 0 || got.InputHash != "g" {
		t.Errorf("a verdict that depends on no function: %+v", got)
	}

	got = newEntry("/mod", result(mutation.StatusNotCovered, "A", []string{"A", "Renamed"}), in)
	if got.Scope != results.ScopePackage || got.InputHash != "w" {
		t.Errorf("a function the hashes do not know: %+v", got)
	}

	// A mutant that does not compile depends on its own function, whatever the
	// tests entered.
	got = newEntry("/mod", result(mutation.StatusNotViable, "B", nil), in)
	if got.Scope != results.ScopeFunction || !slices.Equal(got.FunctionNames, []string{"B"}) || !reusable(got, in) {
		t.Errorf("a mutant that does not compile: %+v", got)
	}

	got = newEntry("/mod", result(mutation.StatusNotViable, "", nil), in)
	if got.Scope != results.ScopeFunction || len(got.Functions) != 0 || len(got.FunctionNames) != 0 || !reusable(got, in) {
		t.Errorf("a mutant that does not compile, outside any function: %+v", got)
	}
}
