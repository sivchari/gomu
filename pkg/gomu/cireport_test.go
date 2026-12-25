package gomu

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

func TestDescribeUndetected_Change(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "a.go")
	if err := os.WriteFile(path, []byte("package a\n\nfunc f(x int) bool { return x < 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	mutant := mutation.Mutant{
		FilePath: path, Type: typeConditional, NodeType: "BinaryExpr", Original: "<", Mutated: "<=",
		StartOffset: 39, EndOffset: 44,
	}
	unreadable := mutant
	unreadable.FilePath = path + ".gone"

	results := []mutation.Result{
		{Status: mutation.StatusSurvived, Mutant: mutant},
		{Status: mutation.StatusNotCovered, Mutant: mutant},
		{Status: mutation.StatusKilled, Mutant: mutant},
		{Status: mutation.StatusSurvived, Mutant: unreadable},
	}

	describeUndetected(results)

	for i, want := range []string{"`x < 1` became `x <= 1`.", "`x < 1` became `x <= 1`.", "", "`<` became `<=`."} {
		if results[i].Change != want {
			t.Errorf("results[%d].Change = %q, want %q", i, results[i].Change, want)
		}
	}
}

// The HTML report of a run lists every mutant, so CI mode must not replace it,
// and the action reads mutation-report.json whatever the format.
func TestInitializeCIComponents_HTMLWritesJSON(t *testing.T) {
	t.Chdir(t.TempDir())

	e := &Engine{}
	e.initializeCIComponents(&RunOptions{CIMode: true, Output: formatHTML})

	if err := e.ciReporter.Generate(&report.Summary{}, e.qualityGate); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat("mutation-report.json"); err != nil {
		t.Errorf("no JSON report: %v", err)
	}

	if _, err := os.Stat("mutation-report.html"); err == nil {
		t.Error("CI mode must not write its own HTML report")
	}
}
