package report

import (
	"encoding/json"
	"strings"
	"testing"

	jsonv2 "github.com/goccy/go-json/v2"
	"github.com/google/go-cmp/cmp"
	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/mutation"
)

func statuses(file string, list ...mutation.Status) []mutation.Result {
	results := make([]mutation.Result, 0, len(list))
	for _, status := range list {
		results = append(results, mutation.Result{Status: status, Mutant: mutation.Mutant{FilePath: file}})
	}

	return results
}

func TestFileReports_Counts(t *testing.T) {
	t.Parallel()

	results := statuses("a.go",
		mutation.StatusKilled,
		mutation.StatusSurvived, mutation.StatusSurvived,
		mutation.StatusNotCovered, mutation.StatusNotCovered, mutation.StatusNotCovered,
		mutation.StatusTimedOut,
		mutation.StatusError,
		mutation.StatusNotViable,
	)
	results = append(results, statuses("b.go", mutation.StatusKilled)...)

	want := map[string]*FileReport{
		"a.go": {
			FilePath: "a.go", TotalMutants: 9, KilledMutants: 1, Survived: 2, NotCovered: 3,
			TimedOut: 1, Errors: 1, NotViable: 1, MutationScore: float64(2) / 7 * 100,
		},
		"b.go": {FilePath: "b.go", TotalMutants: 1, KilledMutants: 1, MutationScore: 100},
	}

	if diff := cmp.Diff(want, FileReports(results)); diff != "" {
		t.Errorf("FileReports() mismatch (-want +got):\n%s", diff)
	}
}

func TestNewDocument_TopLevelNumbers(t *testing.T) {
	t.Parallel()

	summary := &Summary{
		Results:    statuses("a.go", mutation.StatusKilled, mutation.StatusSurvived),
		Statistics: Statistics{Killed: 1, Survived: 1, Score: 50},
	}

	doc := NewDocument(summary)
	doc.QualityGatePassed, doc.QualityGateReason = false, "why"

	// Written as gomu writes it, and read by another library, which sees what
	// scripts see.
	data, err := jsonv2.Marshal(doc, jsonopt.Write)
	if err != nil {
		t.Fatal(err)
	}

	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	if got["mutationScore"] != 50.0 || got["survivedMutants"] != 1.0 {
		t.Errorf("mutationScore = %v, survivedMutants = %v", got["mutationScore"], got["survivedMutants"])
	}

	files, _ := got["files"].(map[string]any)
	if file, _ := files["a.go"].(map[string]any); file["survived"] != 1.0 {
		t.Errorf("files = %v", got["files"])
	}

	if passed, ok := got["qualityGatePassed"].(bool); !ok || passed || got["qualityGateReason"] != "why" {
		t.Errorf("quality gate = %v, %v", got["qualityGatePassed"], got["qualityGateReason"])
	}

	outside, err := jsonv2.Marshal(NewDocument(summary), jsonopt.Write)
	if err != nil || strings.Contains(string(outside), "qualityGate") {
		t.Errorf("a run outside CI mode has no quality gate: %s, %v", outside, err)
	}

	if summary.Files != nil {
		t.Error("NewDocument must leave the summary as it is")
	}

	// The reader of the parts of a split run reads the document as a summary.
	var back Summary
	if err := json.Unmarshal(data, &back); err != nil || len(back.Results) != 2 {
		t.Errorf("Unmarshal into Summary = %d results, %v", len(back.Results), err)
	}
}

func TestNewDocument_OneTested(t *testing.T) {
	t.Parallel()

	doc := NewDocument(&Summary{Statistics: Statistics{Killed: 1, Score: 100}})
	if doc.MutationScore == nil || *doc.MutationScore != 100 {
		t.Errorf("MutationScore = %v, want 100", doc.MutationScore)
	}
}

func TestNewDocument_NothingTested(t *testing.T) {
	t.Parallel()

	files := map[string]*FileReport{"kept.go": {}}
	doc := NewDocument(&Summary{Files: files, Statistics: Statistics{Errors: 1}})

	if doc.MutationScore != nil {
		t.Errorf("MutationScore = %v, want null", *doc.MutationScore)
	}

	if _, ok := doc.Files["kept.go"]; !ok {
		t.Error("the files of the summary must be kept")
	}
}
