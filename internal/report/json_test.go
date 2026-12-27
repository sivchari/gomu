package report

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sivchari/gomu/internal/mutation"
)

// awkward holds what JSON writers disagree on: the characters of HTML, the two
// line separators of JavaScript, control characters and text beyond ASCII.
const awkward = "<a href=\"x\">&</a> 日本語 🧬 \u2028\u2029 \t\n\r\b\f\x00\x1f\x7f \\ /"

// fullSummary has a value in every field the report has.
func fullSummary() *Summary {
	mutant := mutation.Mutant{
		ID: "m1", FilePath: "z.go", Line: 3, Column: 4, StartOffset: 5, EndOffset: 9, NodeType: "BinaryExpr",
		Operand: 1, Type: "arithmetic_binary", Mutator: "arithmetic", Mutators: []string{"arithmetic", "conditional"},
		Original: "a < b", Mutated: awkward, Description: awkward, Context: awkward, Function: "T.F",
	}

	return &Summary{
		TotalFiles: 3, ProcessedFiles: 2, TotalMutants: 2, KilledMutants: 1, ReusedMutants: 1,
		Results: []mutation.Result{
			{
				Mutant: mutant, Status: mutation.StatusSurvived, Change: awkward, Output: awkward, Error: "e",
				ExecutionTime: 12, TestsRun: 3, TestsFailed: 1,
				TestOutput: []mutation.TestInfo{
					{Name: "TestA", Package: "p", Status: "FAIL", Duration: 7, Output: awkward},
					{},
				},
				Engine: "schemata", ExitCode: 2, KilledBy: "TestA", CoveredBy: []string{"TestA", "TestB"},
				LeftOut: []string{"TestC"}, Reused: true,
			},
			{},
		},
		Files: map[string]*FileReport{
			"z.go":        {FilePath: "z.go", TotalMutants: 2, KilledMutants: 1, Survived: 1, TimedOut: 1, Errors: 1, NotViable: 1, NotCovered: 1, MutationScore: 100.0 / 3},
			"a.go":        {FilePath: "a.go", MutationScore: 1e-7},
			"é/<b>&.go":   {FilePath: "é/<b>&.go", MutationScore: 1e21},
			"B.go":        nil,
			"sub/dir2.go": {},
		},
		Duration: 1234567890,
		Statistics: Statistics{
			Killed: 1, Survived: 1, NotCovered: 1, TimedOut: 1, Errors: 1, NotViable: 1, Score: 100.0 / 3, Coverage: 12.5,
			MutationTypes: map[string]TypeStatistics{
				"logical":    {Total: 1, Killed: 1, Survived: 1, NotCovered: 1},
				"arithmetic": {},
				"<custom>":   {Total: 2},
			},
		},
		Timestamp:       time.Date(2026, 1, 2, 3, 4, 5, 600000000, time.FixedZone("", 9*60*60)),
		Version:         "0.1.0",
		PackageFailures: []PackageFailure{{Package: "p", Reason: awkward, Output: awkward}, {}},
		UnreliableTests: []UnreliableTest{{Package: "p", Test: "TestA", Output: awkward}, {}},
		Part: &Part{
			Index: 1, Count: 2, Gomu: "g", Commit: "c", Options: awkward, TestArgs: []string{"-tags=x"},
			Mutants: 2, MutantsHash: "mh", CodeHash: "ch", ChangedLines: true, AllMutants: true,
			Unmutated: 1, LeftOut: 2, Nothing: "n", FailedDirs: []string{"p"},
		},
	}
}

// emptiedSummary has every slice and map empty rather than nil.
func emptiedSummary() *Summary {
	return &Summary{
		Results: []mutation.Result{{
			Mutant:     mutation.Mutant{Mutators: []string{}},
			TestOutput: []mutation.TestInfo{},
			CoveredBy:  []string{},
			LeftOut:    []string{},
		}},
		Files:           map[string]*FileReport{},
		Statistics:      Statistics{Killed: 1, MutationTypes: map[string]TypeStatistics{}},
		PackageFailures: []PackageFailure{},
		UnreliableTests: []UnreliableTest{},
		Part:            &Part{TestArgs: []string{}, FailedDirs: []string{}},
	}
}

// writtenReport returns the content of the JSON report of summary.
func writtenReport(t *testing.T, summary *Summary) []byte {
	t.Helper()
	t.Chdir(t.TempDir())

	generator, err := New("json")
	if err != nil {
		t.Fatal(err)
	}

	if err := generator.generateJSON(summary); err != nil {
		t.Fatalf("generateJSON: %v", err)
	}

	data, err := os.ReadFile("mutation-report.json")
	if err != nil {
		t.Fatal(err)
	}

	return data
}

// The golden files were written with encoding/json: scripts and "gomu merge"
// read this document, so its bytes do not change with the library.
func TestGenerateJSON_Bytes(t *testing.T) {
	for name, summary := range map[string]*Summary{
		"full": fullSummary(), "zero": {}, "emptied": emptiedSummary(),
	} {
		t.Run(name, func(t *testing.T) {
			path := "testdata/json/" + name + ".golden"
			if *update {
				data := writtenReport(t, summary)

				t.Chdir(packageDir)
				assertGolden(t, path, data)

				return
			}

			assertGolden(t, path, writtenReport(t, summary))
		})
	}
}

// packageDir is the directory of this package, for tests that leave it.
var packageDir, _ = os.Getwd()

// A mutant of a string literal and the output of a test may hold any bytes. The
// report is written all the same, each invalid byte replaced.
func TestGenerateJSON_InvalidUTF8(t *testing.T) {
	const invalid = "a\xff\xfeb \xed\xa0\x80 \xe2\x80"

	summary := &Summary{
		Results: []mutation.Result{{
			Mutant:     mutation.Mutant{FilePath: "d\xff/a.go", Original: invalid, Mutated: invalid},
			Status:     mutation.StatusSurvived,
			Output:     invalid,
			TestOutput: []mutation.TestInfo{{Output: invalid}},
		}, {
			// The two paths are the same once their invalid bytes are replaced.
			Mutant: mutation.Mutant{FilePath: "d\xfe/a.go"},
		}},
		Statistics:      Statistics{MutationTypes: map[string]TypeStatistics{invalid: {Total: 1}}},
		PackageFailures: []PackageFailure{{Package: "p", Output: invalid}},
	}

	data := writtenReport(t, summary)
	if !utf8.Valid(data) {
		t.Fatalf("the report is not UTF-8: %q", data)
	}

	var got Document
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("the report does not read back: %v", err)
	}

	want := string([]rune(invalid))
	result := got.Results[0]

	for field, value := range map[string]string{
		"original": result.Mutant.Original, "mutated": result.Mutant.Mutated, "output": result.Output,
		"testOutput": result.TestOutput[0].Output, "packageFailures": got.PackageFailures[0].Output,
	} {
		if value != want {
			t.Errorf("%s = %q, want %q", field, value, want)
		}
	}

	if len(got.Results) != 2 || strings.Count(string(data), `"filePath": "d`) == 0 {
		t.Errorf("a result is missing: %s", data)
	}
}

// FullSummary is fullSummary for the tests of the package from outside.
var FullSummary = fullSummary
