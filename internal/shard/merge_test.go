package shard

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	jsonv2 "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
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

// withDigest makes every report say the mutants of the run have the digest.
func withDigest(reports []Report, digest string) []Report {
	for _, r := range reports {
		r.Summary.Part.MutantsHash = digest
	}

	return reports
}

// Every report is compared with the first, so each difference is tried there and
// in a later one: that puts the changed value on either side of the comparison.
func TestCombine_PartsOfDifferentRuns(t *testing.T) {
	tests := map[string]struct {
		change func(*report.Part)
		want   string
	}{
		"more_parts":     {func(p *report.Part) { p.Count = 4 }, "parts of different splits"},
		"fewer_parts":    {func(p *report.Part) { p.Count = 2 }, "parts of different splits"},
		"gomu":           {func(p *report.Part) { p.Gomu = "g2" }, "different gomu versions"},
		"options":        {func(p *report.Part) { p.Options = "o2" }, "different options"},
		"test_args":      {func(p *report.Part) { p.TestArgs = []string{"-short"} }, "different go test flags"},
		"commit":         {func(p *report.Part) { p.Commit = "c2" }, "different commits"},
		"mutant_count":   {func(p *report.Part) { p.Mutants = 5 }, "different mutants"},
		"mutant_digest":  {func(p *report.Part) { p.MutantsHash = "other" }, "different mutants"},
		"count_and_hash": {func(p *report.Part) { p.Mutants, p.MutantsHash = 5, "other" }, "different mutants"},
		"code":           {func(p *report.Part) { p.CodeHash = "h2" }, "code, tests"},
	}

	for name, tt := range tests {
		for _, at := range []int{0, 2} {
			t.Run(fmt.Sprintf("%s/report_%d", name, at+1), func(t *testing.T) {
				reports := partsOfRun()
				tt.change(reports[at].Summary.Part)

				_, _, err := Combine(reports)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("error = %v, want one with %q", err, tt.want)
				}

				// A difference in the number of parts has a message of its own.
				if !strings.Contains(tt.want, "splits") && !strings.Contains(err.Error(), "not from the same run") {
					t.Errorf("error = %v, want it to say the reports are not of one run", err)
				}
			})
		}
	}
}

// Only the verdicts of the failed package that are not errors already become
// one, wherever in the report they are.
func TestDiscardFailed(t *testing.T) {
	result := func(file string, status mutation.Status, reused bool, message string) mutation.Result {
		return mutation.Result{Mutant: mutation.Mutant{FilePath: file}, Status: status, Reused: reused, Error: message}
	}
	results := func() []mutation.Result {
		return []mutation.Result{
			result("x/a.go", mutation.StatusError, false, "its own"),
			result("x/a.go", mutation.StatusKilled, true, ""),
			result("x/b.go", mutation.StatusSurvived, false, ""),
			result("y/c.go", mutation.StatusError, false, "kept"),
			result("y/c.go", mutation.StatusKilled, true, ""),
		}
	}

	tests := map[string]struct {
		failed string
		reused int
		// changed are the indexes whose verdict is discarded.
		changed []int
	}{
		"first_package": {failed: "x", reused: 1, changed: []int{1, 2}},
		"last_package":  {failed: "y", reused: 1, changed: []int{4}},
		"none":          {failed: "z"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := results()

			if reused := discardFailed(got, map[string]bool{tt.failed: true}); reused != tt.reused {
				t.Errorf("reused = %d, want %d", reused, tt.reused)
			}

			for i, before := range results() {
				r := got[i]

				if !slices.Contains(tt.changed, i) {
					if r.Status != before.Status || r.Error != before.Error || r.Reused != before.Reused {
						t.Errorf("result %d is %+v, want it as it was", i, r)
					}

					continue
				}

				if r.Status != mutation.StatusError || r.Reused || !strings.Contains(r.Error, "did not pass") {
					t.Errorf("result %d is %+v, want an error that says the tests did not pass", i, r)
				}
			}
		})
	}
}

// A test that a part left out is named in the combined report, once however
// many parts left it out.
func TestCombine_UnreliableTests(t *testing.T) {
	reports := partsOfRun()
	flaky := report.UnreliableTest{Package: "./x", Test: "TestFlaky"}
	other := report.UnreliableTest{Package: "./y", Test: "TestFlaky"}

	reports[0].Summary.UnreliableTests = []report.UnreliableTest{flaky}
	reports[1].Summary.UnreliableTests = []report.UnreliableTest{flaky, other}

	sum, _, err := Combine(reports)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(sum.UnreliableTests, []report.UnreliableTest{flaky, other}) {
		t.Errorf("left out = %+v", sum.UnreliableTests)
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
		{"last_missing", func(r []Report) []Report { return r[:2] }, "missing part(s) 3 of 3"},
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
		{"index_zero", func(r []Report) []Report {
			r[2].Summary.Part.Index = 0

			return r
		}, "says it is part 0/3"},
		{"whole_run", func(r []Report) []Report {
			r[2].Summary.Part = nil

			return r
		}, "part3 is not the report of a part"},
		{"cut_short", func(r []Report) []Report {
			r[0].Summary.Results = r[0].Summary.Results[:1]

			return r
		}, "changed or cut short"},
		{"result_twice", func(r []Report) []Report {
			r[0].Summary.Results[1] = r[0].Summary.Results[0]

			return r
		}, "changed or cut short"},
		{"result_extra", func(r []Report) []Report {
			extra := mutation.Result{Mutant: mutation.Mutant{ID: "e", FilePath: "y/y.go", Line: 2}}
			r[2].Summary.Results = append(r[2].Summary.Results, extra)

			return r
		}, "changed or cut short"},
		{"other_mutant", func(r []Report) []Report {
			r[0].Summary.Results[0].Mutant.ID = "e"

			return r
		}, "changed or cut short"},
		// The digest of what the reports hold is compared both ways: it is
		// above the first of these and below the second.
		{"digest_below", func(r []Report) []Report { return withDigest(r, "0") }, "changed or cut short"},
		{"digest_above", func(r []Report) []Report { return withDigest(r, "z") }, "changed or cut short"},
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

	data, err := jsonv2.Marshal(partsOfRun()[0].Summary, jsonopt.Write)
	if err != nil {
		t.Fatal(err)
	}

	write("artifacts/one/"+ReportName, string(data))
	write("artifacts/two/"+ReportName, string(data))
	write("artifacts/two/.gomu/results.json", "{}")
	// Neither a file of another name, one that sorts first among them, nor a
	// directory of this name is a report.
	write("artifacts/two/a.json", "{")
	write("artifacts/"+ReportName+"/"+ReportName, string(data))

	named := write("part3.json", string(data))
	broken := write("broken/"+ReportName, "{")
	empty := filepath.Dir(write("empty/other.json", "{}"))

	reports, err := Load([]string{filepath.Join(dir, "artifacts"), named})
	if err != nil {
		t.Fatal(err)
	}

	if len(reports) != 4 || reports[3].Path != named || reports[1].Summary.Part.Index != 1 || len(reports[1].Summary.Results) != 2 {
		t.Errorf("reports = %+v", reports)
	}

	missing := filepath.Join(dir, "absent")

	for name, tt := range map[string]struct{ path, want string }{
		"missing": {missing, "cannot read " + missing},
		"broken":  {broken, broken + " is not a report"},
		"empty":   {empty, "no " + ReportName + " in " + empty},
	} {
		if _, err := Load([]string{named, tt.path}); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error = %v, want one with %q", name, err, tt.want)
		}
	}
}

// A report that cannot be read fails the load: without it a part would be
// missing for no stated reason, or another copy would stand in for it.
func TestLoad_Unreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("file permissions do not keep this user from reading")
	}

	dir := t.TempDir()
	locked := filepath.Join(dir, "tree", "locked")
	dangling := filepath.Join(dir, "dangling", ReportName)

	for _, path := range []string{filepath.Join(dir, "tree", "a", ReportName), filepath.Join(locked, ReportName)} {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Mkdir(filepath.Dir(dangling), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(dir, "absent"), dangling); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	for _, path := range []string{filepath.Join(dir, "tree"), filepath.Dir(dangling)} {
		if _, err := Load([]string{path}); err == nil || !strings.Contains(err.Error(), "cannot read ") {
			t.Errorf("Load(%s) = %v, want a read error", path, err)
		}
	}
}
