package gomu

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/shard"
)

// shardProject writes a module with one package large enough to be split and
// one small one, and enters it.
func shardProject(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	// The part reports and the merged one hold paths under the module root.
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}

	t.Chdir(dir)

	for _, sub := range []string{"big", "small"} {
		if err := os.Mkdir(sub, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	big := "package big\n"
	for i := range 3 {
		big += fmt.Sprintf("\nfunc F%d(x int) int {\n\tif x > 10 {\n\t\treturn x - 10\n\t}\n\n\treturn (x + 1) / 1\n}\n", i)
	}

	// F0 is checked, F1 only run, and no test reaches F2.
	writeFile(t, "go.mod", "module example.com/split\n\ngo 1.22\n")
	writeFile(t, "big/big.go", big)
	writeFile(t, "big/big_test.go", "package big\n\nimport \"testing\"\n\n"+
		"func TestF0(t *testing.T) {\n\tif F0(1) != 2 || F0(20) != 10 {\n\t\tt.Fatal(\"F0\")\n\t}\n}\n\n"+
		"func TestF1(t *testing.T) { F1(3) }\n")
	writeFile(t, "small/small.go", "package small\n\nfunc Double(x int) int { return x * 2 }\n")
	writeFile(t, "small/small_test.go", "package small\n\nimport \"testing\"\n\n"+
		"func TestDouble(t *testing.T) {\n\tif Double(3) != 6 {\n\t\tt.Fatal(\"Double\")\n\t}\n}\n")

	return dir
}

// shardOptions are those of a run that enforces a threshold nothing meets.
func shardOptions(index, count int) *RunOptions {
	return &RunOptions{
		Workers: 4, Timeout: 60, Output: formatJSON,
		Threshold: 100, ThresholdSet: true, FailOnGate: true,
		ShardIndex: index, ShardCount: count,
	}
}

func runShard(t *testing.T, opts *RunOptions) (string, error) {
	t.Helper()

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}

	var runErr error

	out := captureStdout(t, func() { runErr = engine.Run(t.Context(), "", opts) })

	return out, runErr
}

// verdicts maps the ID of each mutant of the report in dir to its file and
// status.
func verdicts(t *testing.T, summary *report.Summary) map[string]string {
	t.Helper()

	out := make(map[string]string, len(summary.Results))
	for _, r := range summary.Results {
		out[r.Mutant.ID] = r.Mutant.FilePath + " " + string(r.Status)
	}

	if len(out) != len(summary.Results) {
		t.Fatalf("%d results for %d mutants", len(summary.Results), len(out))
	}

	return out
}

func readReport(t *testing.T) *report.Summary {
	t.Helper()

	data, err := os.ReadFile(shard.ReportName)
	if err != nil {
		t.Fatal(err)
	}

	var summary report.Summary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}

	return &summary
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()

	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
		t.Fatal(err)
	}

	writeFile(t, to, string(data))
}

// The verdicts of the parts of a run add up to those of the run on one machine,
// and only the merge judges them.
func TestRun_ShardsAddUpToTheWholeRun(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	t.Setenv("CI_MODE", "")

	dir := shardProject(t)

	if out, err := runShard(t, shardOptions(0, 0)); !errors.Is(err, ErrQualityGate) {
		t.Fatalf("whole run: %v\n%s", err, out)
	}

	whole := readReport(t)
	reports := runEveryPart(t, dir, 5, verdicts(t, whole))

	if err := os.RemoveAll(".gomu"); err != nil {
		t.Fatal(err)
	}

	checkMerge(t, reports, whole)
}

// runEveryPart runs the count parts of the run of dir, whose verdicts are want,
// and returns the directory that holds what each of them would upload.
func runEveryPart(t *testing.T, dir string, count int, want map[string]string) string {
	t.Helper()

	stored := filepath.Join(".gomu", "results.json")
	wantStored := storedIDs(t, dir)
	wholeStore := filepath.Join(t.TempDir(), "results.json")
	copyFile(t, stored, wholeStore)

	// With the results CI restores comes one of a mutant that is no longer
	// generated, which a part drops as a run on one machine does.
	restored, err := results.Open(wholeStore)
	if err != nil {
		t.Fatal(err)
	}

	restored.Put([]results.Entry{{ID: "gone", File: "big/big.go", Status: mutation.StatusKilled}})

	if err := restored.Save(); err != nil {
		t.Fatal(err)
	}

	reports := t.TempDir()
	parts := make(map[string]string)
	listed, empty := 0, 0

	for i := 1; i <= count; i++ {
		// The first part finds the results of the whole run, as where CI
		// restores them; the others start from nothing.
		if err := os.RemoveAll(".gomu"); err != nil {
			t.Fatal(err)
		}

		if i == 1 {
			copyFile(t, wholeStore, stored)
		}

		part := runOnePart(t, i, count, len(want))
		if len(part) == 0 {
			empty++
		}

		for id, verdict := range part {
			if other, ok := parts[id]; ok {
				t.Errorf("mutant %s is in two parts: %s and %s", id, other, verdict)
			}

			parts[id] = verdict
		}

		copyFile(t, shard.ReportName, filepath.Join(reports, fmt.Sprint(i), shard.ReportName))

		if _, err := os.Stat(stored); err == nil {
			copyFile(t, stored, filepath.Join(reports, fmt.Sprint(i), stored))
		}

		if got := storedIDs(t, dir); i == 1 && len(got) != len(wantStored) {
			t.Errorf("part 1 left %d of %d stored results", len(got), len(wantStored))
		}

		dry := shardOptions(i, count)
		dry.DryRun = true

		out, err := runShard(t, dry)
		if err != nil {
			t.Fatalf("dry run of part %d: %v", i, err)
		}

		listed += strings.Count(out, "\n  L")
	}

	// big is split in three and small is one more, so one part is empty.
	if empty != 1 {
		t.Errorf("%d parts have no mutant, want 1", empty)
	}

	if listed != len(want) {
		t.Errorf("the dry runs list %d mutants in all, want %d", listed, len(want))
	}

	return reports
}

// runOnePart runs part i of count, of a run of total mutants, and returns its
// verdicts.
func runOnePart(t *testing.T, i, count, total int) map[string]string {
	t.Helper()

	opts := shardOptions(i, count)
	opts.Fresh = true
	opts.ThresholdSet = i%2 == 0

	out, err := runShard(t, opts)
	if err != nil {
		t.Fatalf("part %d: %v\n%s", i, err, out)
	}

	if !strings.Contains(out, "left to \"gomu merge\"") || strings.Contains(out, "Quality Gate") {
		t.Errorf("part %d judges the run:\n%s", i, out)
	}

	part := readReport(t)
	if part.Part == nil || part.Part.Index != i || part.Part.Mutants != total {
		t.Fatalf("part %d: description %+v", i, part.Part)
	}

	return verdicts(t, part)
}

// checkMerge merges the parts found under reports and compares the outcome with
// whole, the report of the run on one machine.
func checkMerge(t *testing.T, reports string, whole *report.Summary) {
	t.Helper()

	opts := &MergeOptions{Output: formatJSON, Threshold: 100, ThresholdSet: true, FailOnGate: true}

	var err error

	out := captureStdout(t, func() { err = Merge(t.Context(), []string{reports}, opts) })
	if !errors.Is(err, ErrQualityGate) {
		t.Fatalf("merge: %v\n%s", err, out)
	}

	merged := readReport(t)
	want, got := verdicts(t, whole), verdicts(t, merged)

	data, err := os.ReadFile(shard.ReportName)
	if err != nil {
		t.Fatal(err)
	}

	var doc report.Document
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}

	if doc.QualityGatePassed == nil || *doc.QualityGatePassed || !strings.Contains(doc.QualityGateReason, "threshold of 100.0%") {
		t.Errorf("merged report has no failed gate: %s", doc.QualityGateReason)
	}

	if !maps.Equal(got, want) {
		t.Errorf("merged verdicts differ from those of the whole run:\n got %v\nwant %v", got, want)
	}

	statuses := make(map[mutation.Status]int)
	for _, r := range merged.Results {
		statuses[r.Status]++
	}

	for _, s := range []mutation.Status{mutation.StatusKilled, mutation.StatusSurvived, mutation.StatusNotCovered, mutation.StatusNotViable} {
		if statuses[s] == 0 {
			t.Errorf("the fixture has no %s mutant: %v", s, statuses)
		}
	}

	if merged.Statistics.Score != whole.Statistics.Score || merged.ProcessedFiles != whole.ProcessedFiles || merged.Part != nil {
		t.Errorf("merged summary differs: score %v and %v, files %d and %d",
			merged.Statistics.Score, whole.Statistics.Score, merged.ProcessedFiles, whole.ProcessedFiles)
	}

	// The merge left the results of every part for the next run to reuse.
	if out, err := runShard(t, shardOptions(0, 0)); !errors.Is(err, ErrQualityGate) {
		t.Fatalf("run after merge: %v\n%s", err, out)
	}

	if after := readReport(t); after.ReusedMutants != len(want) {
		t.Errorf("the run after the merge reused %d of %d results", after.ReusedMutants, len(want))
	}

	out = captureStdout(t, func() { err = Merge(t.Context(), []string{filepath.Join(reports, "1")}, opts) })
	if err == nil || !strings.Contains(err.Error(), "missing part(s) 2, 3, 4, 5 of 5") {
		t.Errorf("merge of one part: %v\n%s", err, out)
	}
}

// A run with nothing to mutate still writes parts, which merge into success.
func TestRun_ShardsOfNothing(t *testing.T) {
	setupChangedLinesRun(t, "return x + 2")

	reports := t.TempDir()

	for i := 1; i <= 2; i++ {
		opts := shardOptions(i, 2)
		opts.Incremental, opts.ChangedLines, opts.BaseSHA = true, true, "HEAD"

		out, err := runShard(t, opts)
		if err != nil {
			t.Fatalf("part %d: %v\n%s", i, err, out)
		}

		copyFile(t, shard.ReportName, filepath.Join(reports, fmt.Sprint(i), shard.ReportName))
	}

	var err error

	out := captureStdout(t, func() {
		err = Merge(t.Context(), []string{reports}, &MergeOptions{Threshold: 100, ThresholdSet: true, FailOnGate: true})
	})
	if err != nil || !strings.Contains(out, noChangedLineMutants) {
		t.Errorf("merge: %v\n%s", err, out)
	}
}

func TestRun_ShardOptionsThatMakeNoSense(t *testing.T) {
	tests := map[string]*RunOptions{
		"index_past_count": {ShardIndex: 5, ShardCount: 4},
		"no_index":         {ShardCount: 4},
		"no_count":         {ShardIndex: 1},
		"with_only":        {ShardIndex: 1, ShardCount: 2, Only: []string{"abc"}},
	}

	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			if err := validateRun(opts); err == nil {
				t.Error("the options are accepted")
			}
		})
	}

	if err := validateRun(&RunOptions{ShardIndex: 1, ShardCount: 1, Only: []string{"abc"}}); err != nil {
		t.Errorf("1/1 is the whole run: %v", err)
	}
}
