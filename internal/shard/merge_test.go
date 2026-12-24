package shard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

// partsOfRun returns the reports of the three parts of a run over the mutants
// of two packages, as the parts would write them.
func partsOfRun() []Report {
	mutants := []mutation.Mutant{
		{ID: "a", FilePath: "x/x.go", Line: 1},
		{ID: "b", FilePath: "x/x.go", Line: 2},
		{ID: "c", FilePath: "y/y.go", Line: 1},
		{ID: "d", FilePath: "x/x.go", Line: 3},
	}
	split := [][]int{{3, 0}, {1, 2}, {}}
	reports := make([]Report, len(split))

	for i, members := range split {
		summary := &report.Summary{
			TotalFiles: 2,
			Duration:   time.Duration(i+1) * time.Second,
			Part: &report.Part{
				Index: i + 1, Count: len(split), Gomu: "g1", Commit: "c1", Options: "o1",
				Mutants: len(mutants), MutantsHash: Hash(mutants), CodeHash: "h1",
			},
		}

		for _, at := range members {
			summary.Results = append(summary.Results, mutation.Result{Mutant: mutants[at], Status: mutation.StatusKilled})
		}

		reports[i] = Report{Path: "part" + string(rune('1'+i)), Summary: summary}
	}

	return reports
}

func TestCombine(t *testing.T) {
	reports := partsOfRun()
	reports[0].Summary.ReusedMutants = 1
	reports[0].Summary.Results[0].Reused = true

	// The order the reports are given in does not matter.
	slices.Reverse(reports)

	sum, whole, err := Combine(reports)
	if err != nil {
		t.Fatal(err)
	}

	ids := make([]string, 0, len(sum.Results))
	for _, r := range sum.Results {
		ids = append(ids, r.Mutant.ID)
	}

	if got := strings.Join(ids, ""); got != "abdc" {
		t.Errorf("results are %q, want them in source order, \"abdc\"", got)
	}

	if sum.TotalMutants != 4 || sum.ProcessedFiles != 2 || sum.TotalFiles != 2 || sum.ReusedMutants != 1 || sum.Duration != 3*time.Second {
		t.Errorf("summary = %+v", sum)
	}

	if whole.Index != 0 || whole.Count != 3 {
		t.Errorf("part = %+v", whole)
	}
}

// The tests of a package that fail in one part say nothing about its mutants in
// any part, as on one machine.
func TestCombine_FailedPackage(t *testing.T) {
	reports := partsOfRun()
	failure := report.PackageFailure{Package: "./x", Reason: "tests failed"}

	reports[0].Summary.Part.FailedDirs = []string{"x"}
	reports[0].Summary.PackageFailures = []report.PackageFailure{failure}
	reports[1].Summary.Part.FailedDirs = []string{"x"}
	reports[1].Summary.PackageFailures = []report.PackageFailure{failure}
	reports[1].Summary.Results[0].Reused = true
	reports[1].Summary.ReusedMutants = 1

	sum, _, err := Combine(reports)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range sum.Results {
		want := mutation.StatusError
		if r.Mutant.FilePath == "y/y.go" {
			want = mutation.StatusKilled
		}

		if r.Status != want {
			t.Errorf("%s is %s, want %s", r.Mutant.ID, r.Status, want)
		}
	}

	if len(sum.PackageFailures) != 1 || sum.ReusedMutants != 0 {
		t.Errorf("failures = %v, reused = %d", sum.PackageFailures, sum.ReusedMutants)
	}
}

func TestCombine_Errors(t *testing.T) {
	tests := []struct {
		name   string
		change func([]Report) []Report
		want   string
	}{
		{"none", func([]Report) []Report { return nil }, "no reports"},
		{"missing", func(r []Report) []Report { return []Report{r[0], r[2]} }, "missing part(s) 2 of 3"},
		{"only_one", func(r []Report) []Report { return r[2:] }, "missing part(s) 1, 2 of 3"},
		{"twice", func(r []Report) []Report { return append(r, r[1]) }, "part 2/3 is given twice"},
		{"instead_of_one", func(r []Report) []Report { return []Report{r[0], r[1], r[1]} }, "part 2/3 is given twice"},
		{"other_split", func(r []Report) []Report {
			r[2].Summary.Part.Count = 4

			return r
		}, "parts of different splits"},
		{"bad_index", func(r []Report) []Report {
			r[2].Summary.Part.Index = 4

			return r
		}, "says it is part 4/3"},
		{"whole_run", func(r []Report) []Report {
			r[2].Summary.Part = nil

			return r
		}, "part3 is not the report of a part"},
		{"gomu", func(r []Report) []Report {
			r[2].Summary.Part.Gomu = "g2"

			return r
		}, "different gomu versions (g1 and g2)"},
		{"options", func(r []Report) []Report {
			r[2].Summary.Part.Options = "o2"

			return r
		}, "different options"},
		{"test_args", func(r []Report) []Report {
			r[2].Summary.Part.TestArgs = []string{"-short"}

			return r
		}, "different go test flags"},
		{"commit", func(r []Report) []Report {
			r[2].Summary.Part.Commit = "c2"

			return r
		}, "different commits (c1 and c2)"},
		{"mutant_count", func(r []Report) []Report {
			r[2].Summary.Part.Mutants = 5

			return r
		}, "different mutants"},
		{"mutant_set", func(r []Report) []Report {
			r[2].Summary.Part.MutantsHash = "other"

			return r
		}, "different mutants"},
		{"code", func(r []Report) []Report {
			r[2].Summary.Part.CodeHash = "h2"

			return r
		}, "code, tests"},
		{"cut_short", func(r []Report) []Report {
			r[0].Summary.Results = r[0].Summary.Results[:1]

			return r
		}, "changed or cut short"},
		{"result_twice", func(r []Report) []Report {
			r[0].Summary.Results[1] = r[0].Summary.Results[0]

			return r
		}, "changed or cut short"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := Combine(tt.change(partsOfRun()))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one with %q", err, tt.want)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()

	write := func(path, content string) string {
		t.Helper()

		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	data, err := json.Marshal(partsOfRun()[0].Summary)
	if err != nil {
		t.Fatal(err)
	}

	write("artifacts/one/"+ReportName, string(data))
	write("artifacts/two/"+ReportName, string(data))
	write("artifacts/two/.gomu/results.json", "{}")
	named := write("part3.json", string(data))
	broken := write("broken/"+ReportName, "{")
	empty := filepath.Dir(write("empty/other.json", "{}"))

	reports, err := Load([]string{filepath.Join(dir, "artifacts"), named})
	if err != nil {
		t.Fatal(err)
	}

	if len(reports) != 3 || reports[2].Path != named || reports[0].Summary.Part.Index != 1 || len(reports[1].Summary.Results) != 2 {
		t.Errorf("reports = %+v", reports)
	}

	for name, path := range map[string]string{
		"missing": filepath.Join(dir, "absent"),
		"broken":  broken,
		"empty":   empty,
	} {
		if _, err := Load([]string{named, path}); err == nil {
			t.Errorf("%s: Load succeeded", name)
		}
	}
}
