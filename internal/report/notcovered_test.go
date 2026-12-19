package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// notCoveredResults is a run in which one mutant is killed, one survives and
// two are not covered by any test.
func notCoveredResults() []mutation.Result {
	m := func(id string) mutation.Mutant {
		return mutation.Mutant{ID: id, FilePath: "a.go", Line: 3, Column: 4, Type: "arithmetic_binary", Original: "+", Mutated: "-", Description: "swap"}
	}

	return []mutation.Result{
		{Mutant: m("1"), Status: mutation.StatusKilled, KilledBy: "TestAdd", CoveredBy: []string{"TestAdd", "TestSum"}},
		{Mutant: m("2"), Status: mutation.StatusSurvived, CoveredBy: []string{"TestAdd"}},
		{Mutant: m("3"), Status: mutation.StatusNotCovered},
		{Mutant: m("4"), Status: mutation.StatusNotCovered},
	}
}

// TestCalculateStatistics_NotCovered counts the mutants no test runs apart from
// the survivors and, like survivors, leaves them in the score.
func TestCalculateStatistics_NotCovered(t *testing.T) {
	g, err := New("json")
	if err != nil {
		t.Fatal(err)
	}

	stats := g.calculateStatistics(notCoveredResults())

	if stats.Killed != 1 || stats.Survived != 1 || stats.NotCovered != 2 {
		t.Errorf("stats = %+v, want 1 killed, 1 survived, 2 not covered", stats)
	}

	if stats.Score != 25 {
		t.Errorf("score = %v, want 1 of 4 mutants", stats.Score)
	}

	if got := stats.MutationTypes["arithmetic_binary"]; got.NotCovered != 2 || got.Survived != 1 {
		t.Errorf("type statistics = %+v", got)
	}
}

func TestFormatTextReport_NotCovered(t *testing.T) {
	g, _ := New("text")
	summary := &Summary{TotalMutants: 4, Results: notCoveredResults()}
	summary.Statistics = g.calculateStatistics(summary.Results)

	text := g.formatTextReport(summary)

	for _, want := range []string{"Survived:   1 (25.0%)", "Not covered: 2 (50.0%)", "Not Covered Mutants"} {
		if !strings.Contains(text, want) {
			t.Errorf("the text report lacks %q:\n%s", want, text)
		}
	}

	// A run without any leaves the report as it was.
	summary.Results = summary.Results[:2]
	summary.Statistics = g.calculateStatistics(summary.Results)

	if text := g.formatTextReport(summary); strings.Contains(text, "Not covered") || strings.Contains(text, "Not Covered") {
		t.Errorf("a report without such mutants mentions them:\n%s", text)
	}
}

// TestGenerateJSON_KilledByAndCoveredBy keeps what the engine knows of the
// tests in the report.
func TestGenerateJSON_KilledByAndCoveredBy(t *testing.T) {
	t.Chdir(t.TempDir())

	g, _ := New("json")
	summary := &Summary{TotalMutants: 4, Results: notCoveredResults()}

	if err := g.Generate(summary); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(".", "mutation-report.json"))
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Statistics struct {
			NotCovered int `json:"notCovered"`
		}
		Results []struct {
			Status    string
			KilledBy  string
			CoveredBy []string
		}
	}

	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	if got.Statistics.NotCovered != 2 {
		t.Errorf("notCovered = %d", got.Statistics.NotCovered)
	}

	if r := got.Results[0]; r.KilledBy != "TestAdd" || len(r.CoveredBy) != 2 {
		t.Errorf("killed result = %+v", r)
	}

	if r := got.Results[2]; r.Status != "NOT_COVERED" || r.KilledBy != "" || len(r.CoveredBy) != 0 {
		t.Errorf("not covered result = %+v", r)
	}
}

func TestGenerateHTML_NotCovered(t *testing.T) {
	t.Chdir(t.TempDir())

	g, _ := New("html")
	summary := &Summary{TotalMutants: 4, Results: notCoveredResults()}

	if err := g.Generate(summary); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile("mutation-report.html")
	if err != nil {
		t.Fatal(err)
	}

	html := string(data)

	for _, want := range []string{`class="stat-item not-covered"`, "Not Covered (50.0%)", `data-filter="NOT_COVERED"`, "Killed by: <code>TestAdd</code>", "Covered by: <code>TestAdd, TestSum</code>"} {
		if !strings.Contains(html, want) {
			t.Errorf("the HTML report lacks %q", want)
		}
	}
}
