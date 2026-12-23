package gomu

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

func runChangedLinesGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)

	cmd.Dir = dir

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}

	return strings.TrimSpace(string(out))
}

func setupChangedLinesRun(t *testing.T, updated string) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)

	git := func(args ...string) { runChangedLinesGit(t, dir, args...) }
	git("init", "-b", "main")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "Test")
	writeFile(t, filepath.Join(dir, "go.mod"), testModuleContent)

	source := "package example\n\nfunc Legacy(x int) int {\n return x * 2\n}\n\nfunc Updated(x int) int {\n return x + 1\n}\n"
	writeFile(t, filepath.Join(dir, "source.go"), source)
	writeFile(t, filepath.Join(dir, "source_test.go"), `package example
import "testing"
func TestUpdated(t *testing.T) {
 for _, x := range []int{0, 2} {
  if got := Updated(x); got != x + 2 { t.Fatalf("Updated(%d) = %d", x, got) }
 }
}
`)
	git("add", ".")
	git("commit", "-m", "base fixture")
	git("checkout", "-b", "feature")
	writeFile(t, filepath.Join(dir, "source.go"), strings.Replace(source, "return x + 1", updated, 1))
	git("add", ".")
	git("commit", "-m", "update fixture")

	return dir
}

func runChangedLinesEngine(t *testing.T, opts *RunOptions) (string, error) {
	t.Helper()

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}

	var runErr error

	out := captureStdout(t, func() { runErr = engine.Run(context.Background(), ".", opts) })

	return out, runErr
}

func readChangedLinesSummary(t *testing.T, dir string) report.Summary {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(dir, "mutation-report.json"))
	if err != nil {
		t.Fatal(err)
	}

	var summary report.Summary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}

	return summary
}

func TestChangedLinesRunSelectionAndHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	for _, engine := range []string{"schemata", "overlay"} {
		t.Run(engine, func(t *testing.T) {
			checkChangedLinesRunSelectionAndHistory(t, engine)
		})
	}
}

func checkChangedLinesRunSelectionAndHistory(t *testing.T, engine string) {
	t.Helper()
	dir := setupChangedLinesRun(t, "return x + 2")
	historyPath := filepath.Join(dir, ".gomu", "results.json")
	opts := &RunOptions{
		Engine: engine, ChangedLines: true, Incremental: true, DryRun: true, Output: "json",
		Workers: 1, Timeout: 10, Threshold: 100, FailOnGate: true,
	}

	dry, err := runChangedLinesEngine(t, opts)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(dry, "Changed lines: 8-8") || !strings.Contains(dry, "L8-8") {
		t.Errorf("missing selection ranges: %s", dry)
	}

	opts.DryRun = false

	out, err := runChangedLinesEngine(t, opts)
	if err != nil {
		t.Fatalf("changed-lines run failed: %v\n%s", err, out)
	}

	summary := readChangedLinesSummary(t, dir)
	if len(summary.Results) == 0 || summary.Statistics.Score != 100 {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	for _, r := range summary.Results {
		if r.Mutant.Line < 7 {
			t.Errorf("Legacy mutant executed: %+v", r.Mutant)
		}

		if !strings.Contains(dry, fmt.Sprintf("L%d:%d", r.Mutant.Line, r.Mutant.Column)) || !strings.Contains(dry, r.Mutant.Description) {
			t.Errorf("executed mutant missing from dry-run: %+v", r.Mutant)
		}
	}

	if !strings.Contains(dry, fmt.Sprintf("Total: %d mutant(s)", len(summary.Results))) {
		t.Errorf("dry-run selection differs from execution: %s", dry)
	}

	if _, err := os.Stat(historyPath); !os.IsNotExist(err) {
		t.Errorf("partial run created history: %v", err)
	}

	// The ordinary run must still mutate Legacy. Reuse its history for the CI run.
	_, err = runChangedLinesEngine(t, &RunOptions{Engine: engine, Output: "json", Workers: 1, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}

	summary = readChangedLinesSummary(t, dir)
	foundLegacy := false

	for _, r := range summary.Results {
		foundLegacy = foundLegacy || r.Mutant.Line < 7
	}

	if !foundLegacy {
		t.Error("partial run suppressed later ordinary analysis")
	}

	before, err := os.ReadFile(historyPath)
	if err != nil {
		t.Fatal(err)
	}

	opts.CIMode = true
	opts.Output = ""

	out, err = runChangedLinesEngine(t, opts)
	if err != nil || !strings.Contains(out, "Quality Gate: PASSED (Score: 100.0%, "+report.ScoreFormula+")") {
		t.Errorf("excluded Legacy survivors affected gate: %v\n%s", err, out)
	}

	after, err := os.ReadFile(historyPath)
	if err != nil || string(before) != string(after) {
		t.Errorf("history changed: %v", err)
	}
}

func TestChangedLinesSelectedSurvivorsFailGate(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := setupChangedLinesRun(t, "return x + 0")
	writeFile(t, filepath.Join(dir, "source_test.go"), `package example
import "testing"
func TestUpdated(t *testing.T) {
 if got := Updated(0); got != 0 { t.Fatalf("Updated(0) = %d", got) }
}
`)

	out, err := runChangedLinesEngine(t, &RunOptions{
		ChangedLines: true, Incremental: true, Workers: 1, Timeout: 10,
		CIMode: true, Threshold: 100, FailOnGate: true,
	})
	if err == nil || !strings.Contains(err.Error(), "quality gate failed") || !strings.Contains(out, "Quality Gate: FAILED") {
		t.Errorf("selected survivors did not fail gate: %v\n%s", err, out)
	}
}

func TestChangedLinesErrorsAndEmpty(t *testing.T) {
	t.Run("conflicting flags", func(t *testing.T) {
		t.Chdir(t.TempDir())

		_, err := runChangedLinesEngine(t, &RunOptions{ChangedLines: true})
		if err == nil || !strings.Contains(err.Error(), "--incremental=false") {
			t.Errorf("conflicting flags error = %v", err)
		}
	})

	for _, dry := range []bool{false, true} {
		t.Run(fmt.Sprintf("no_eligible_mutants_dry_%t", dry), func(t *testing.T) {
			dir := setupChangedLinesRun(t, "return x + 2")
			path := filepath.Join(dir, "source.go")

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			writeFile(t, path, "// Package example demonstrates selection.\n"+string(data))
			runChangedLinesGit(t, dir, "add", "source.go")
			runChangedLinesGit(t, dir, "commit", "-m", "documentation fixture")

			opts := &RunOptions{ChangedLines: true, Incremental: true, DryRun: dry, BaseBranch: "HEAD~1", CIMode: true, Threshold: 100, FailOnGate: true}

			out, err := runChangedLinesEngine(t, opts)
			if err != nil || !strings.Contains(out, "No mutants selected from changed lines; skipped") {
				t.Errorf("no eligible mutants: %v\n%s", err, out)
			}

			if strings.Contains(out, "0.0%") {
				t.Errorf("empty selection presented as a measured score: %s", out)
			}
		})
		t.Run(fmt.Sprintf("empty_dry_%t", dry), func(t *testing.T) {
			dir := setupChangedLinesRun(t, "return x + 2")
			opts := &RunOptions{ChangedLines: true, Incremental: true, DryRun: dry, BaseBranch: "HEAD", CIMode: true, Threshold: 100, FailOnGate: true}

			out, err := runChangedLinesEngine(t, opts)
			if err != nil || !strings.Contains(out, "No mutants selected from changed lines; skipped") {
				t.Errorf("empty run: %v\n%s", err, out)
			}

			if _, err := os.Stat(filepath.Join(dir, ".gomu", "results.json")); !os.IsNotExist(err) {
				t.Errorf("empty run created history: %v", err)
			}
		})
	}

	for _, dry := range []bool{false, true} {
		t.Run(fmt.Sprintf("invalid_source_dry_%t", dry), func(t *testing.T) {
			dir := setupChangedLinesRun(t, "return )")

			out, err := runChangedLinesEngine(t, &RunOptions{ChangedLines: true, Incremental: true, DryRun: dry})
			if err == nil || strings.Contains(out, "skipped") {
				t.Errorf("invalid source treated as empty: %v\n%s", err, out)
			}

			if _, err := os.Stat(filepath.Join(dir, ".gomu", "results.json")); !os.IsNotExist(err) {
				t.Errorf("failed run created history: %v", err)
			}
		})
	}
}

func TestChangedLinesUsesBaseSHAAndBuildTags(t *testing.T) {
	dir := setupChangedLinesRun(t, "return x + 2")
	base := runChangedLinesGit(t, dir, "rev-parse", "HEAD")

	writeFile(t, filepath.Join(dir, "tagged.go"), "//go:build changedlines\n\npackage example\n\nfunc Tagged(x int) int { return x + 2 }\n")
	runChangedLinesGit(t, dir, "add", "tagged.go")
	runChangedLinesGit(t, dir, "commit", "-m", "add tagged source")

	for _, tt := range []struct {
		name     string
		testArgs []string
		baseSHA  string
		want     string
	}{
		{name: "working tree inactive", want: noChangedLineMutants},
		{name: "working tree active", testArgs: []string{"-tags=changedlines"}, want: "tagged.go ("},
		{name: "inactive", baseSHA: base, want: noChangedLineMutants},
		{name: "active", baseSHA: base, testArgs: []string{"-tags=changedlines"}, want: "tagged.go ("},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// A base commit that is named wins over the branch.
			branch := base
			if tt.baseSHA != "" {
				branch = "missing-branch"
			}

			opts := &RunOptions{
				ChangedLines: true, Incremental: true, DryRun: true,
				BaseBranch: branch, BaseSHA: tt.baseSHA, TestArgs: tt.testArgs,
			}

			out, err := runChangedLinesEngine(t, opts)
			if err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(out, tt.want) || strings.Contains(out, "source.go (") {
				t.Errorf("dry run = %q, want %q and no source.go mutations", out, tt.want)
			}
		})
	}
}

func TestChangedLinesConservativeOverlap(t *testing.T) {
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	dir := setupChangedLinesRun(t, "return x + 2")
	// Match Git's physical paths when the temporary directory uses a symlink.
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	t.Chdir(dir)

	base := `package example

func Legacy(x int) int {
 return x * 2
}

func Updated(x int) int {
 if x > 0 {
  return x +
   1
 }
 return x
}
`
	path := filepath.Join(dir, "source.go")
	writeFile(t, path, base)
	runChangedLinesGit(t, dir, "add", "source.go")
	runChangedLinesGit(t, dir, "commit", "-m", "multiline base fixture")
	writeFile(t, path, strings.Replace(base, "   1", "   2", 1))
	runChangedLinesGit(t, dir, "add", "source.go")
	runChangedLinesGit(t, dir, "commit", "-m", "multiline change fixture")

	opts := &RunOptions{ChangedLines: true, Incremental: true, DryRun: true, BaseBranch: "HEAD~1"}

	multilineOut, err := runChangedLinesEngine(t, opts)
	if err != nil {
		t.Fatal(err)
	}

	// A comment-only edit inside the if selects its containing nodes, but
	// does not select the unchanged expression on the following lines.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(t, path, strings.Replace(string(data), "  return x +", "  // Explain the branch.\n  return x +", 1))
	runChangedLinesGit(t, dir, "add", "source.go")
	runChangedLinesGit(t, dir, "commit", "-m", "comment fixture")

	commentOut, err := runChangedLinesEngine(t, opts)
	if err != nil {
		t.Fatal(err)
	}

	t.Chdir(packageDir)
	t.Run("multiline", func(t *testing.T) {
		assertGolden(t, filepath.Join("testdata", "dryrun", "changed_lines_multiline.golden"), []byte(multilineOut))
	})
	t.Run("comment", func(t *testing.T) {
		assertGolden(t, filepath.Join("testdata", "dryrun", "changed_lines_comment.golden"), []byte(commentOut))
	})
}

func TestChangedLinesDirtyCandidates(t *testing.T) {
	for _, staged := range []bool{false, true} {
		for _, change := range []string{"deleted", "tagged", "generated"} {
			for _, dry := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/staged=%t/dry=%t", change, staged, dry), func(t *testing.T) {
					dir := setupChangedLinesRun(t, "return x + 2")
					path := filepath.Join(dir, "source.go")

					data, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}

					switch change {
					case "deleted":
						if err := os.Remove(path); err != nil {
							t.Fatal(err)
						}
					case "tagged":
						writeFile(t, path, "//go:build never_enabled\n\n"+string(data))
					case "generated":
						writeFile(t, path, "// Code generated by test. DO NOT EDIT.\n"+string(data))
					}

					if staged {
						runChangedLinesGit(t, dir, "add", "-A")
					}

					// Only a comparison of commits needs the files to match HEAD.
					_, err = runChangedLinesEngine(t, &RunOptions{ChangedLines: true, Incremental: true, DryRun: dry, BaseSHA: "main"})
					if err == nil || !strings.Contains(err.Error(), "source.go") {
						t.Fatalf("expected dirty source error, got %v", err)
					}
				})
			}
		}
	}
}

func TestChangedLinesIgnoreFileTarget(t *testing.T) {
	dir := setupChangedLinesRun(t, "return x + 2")
	writeFile(t, filepath.Join(dir, ".gomuignore"), "source.go\n")
	writeFile(t, filepath.Join(dir, "source.go"), "package example\n")

	for _, target := range []string{".", "source.go"} {
		opts := &RunOptions{ChangedLines: true, Incremental: true, DryRun: true}

		engine, err := NewEngine(opts)
		if err != nil {
			t.Fatal(err)
		}

		if err := engine.Run(t.Context(), target, opts); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChangedLinesMergedSpan(t *testing.T) {
	m := mutation.Mutant{
		ID: "stable", SelectionStartLine: 3, SelectionEndLine: 4,
		SelectionAlternatives: []analysis.LineRange{{Start: 7, End: 8}},
	}
	if selectChangedSpan(&m, analysis.LineRange{Start: 5, End: 6}) {
		t.Fatal("selected a line between disjoint generating nodes")
	}

	if !selectChangedSpan(&m, analysis.LineRange{Start: 8, End: 8}) ||
		m.ID != "stable" || m.SelectionStartLine != 7 || m.SelectionEndLine != 8 {
		t.Fatalf("lost alternate generating span or identity: %+v", m)
	}
}

func TestWorkingTreeRun(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	for _, engine := range []string{"schemata", "overlay"} {
		t.Run(engine, func(t *testing.T) {
			dir := setupChangedLinesRun(t, "return x + 3")
			path := filepath.Join(dir, "source.go")

			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			writeFile(t, path, "// On disk only.\n"+strings.Replace(string(source), "return x + 3", "return x + 2", 1))

			history := filepath.Join(dir, ".gomu", "results.json")
			if err := os.Mkdir(filepath.Dir(history), 0700); err != nil {
				t.Fatal(err)
			}

			writeFile(t, history, "existing results\n")

			opts := &RunOptions{
				Engine: engine, ChangedLines: true, Incremental: true, DryRun: true,
				BaseBranch: "HEAD^", TestArgs: []string{"-short", "-count=1"},
				NoTestSelection: engine == "overlay", Workers: 1, Timeout: 10,
				CIMode: true, Threshold: 100, FailOnGate: true, Output: "json",
			}
			if engine == string(execution.ModeSchemata) {
				opts.Verify = 1
			}

			dry, err := runChangedLinesEngine(t, opts)
			if err != nil || !strings.Contains(dry, "L9-9") {
				t.Fatalf("dry-run: %v\n%s", err, dry)
			}

			opts.DryRun = false

			out, err := runChangedLinesEngine(t, opts)
			if err != nil || !strings.Contains(out, "Quality Gate: PASSED (Score: 100.0%") {
				t.Fatalf("CI run: %v\n%s", err, out)
			}

			summary := readChangedLinesSummary(t, dir)
			if summary.TotalMutants == 0 || summary.KilledMutants != summary.TotalMutants ||
				!strings.Contains(dry, fmt.Sprintf("Total: %d mutant(s)", summary.TotalMutants)) {
				t.Fatalf("unexpected CI totals: %+v\n%s", summary, dry)
			}

			got, err := os.ReadFile(history)
			if err != nil || string(got) != "existing results\n" {
				t.Errorf("stored results changed: %v", err)
			}
		})
	}
}

func TestWorkingTreeOnlyTestsChanged(t *testing.T) {
	dir := setupChangedLinesRun(t, "return x + 2")
	writeFile(t, filepath.Join(dir, "source_test.go"), "package example\n")

	out, err := runChangedLinesEngine(t, &RunOptions{
		ChangedLines: true, Incremental: true, BaseBranch: "HEAD",
		CIMode: true, Threshold: 100, FailOnGate: true, Output: "json",
	})
	if err != nil || !strings.Contains(out, "Quality Gate: SKIPPED") || strings.Contains(out, "PASSED") ||
		!strings.Contains(out, "tests changed but no line to mutate") {
		t.Fatalf("empty gate: %v\n%s", err, out)
	}

	if _, err := os.Stat(filepath.Join(dir, "mutation-report.json")); !os.IsNotExist(err) {
		t.Errorf("unexpected score report: %v", err)
	}
}

func TestWorkingTreeGoBuildPreservesIndex(t *testing.T) {
	dir := setupChangedLinesRun(t, "return x + 2")
	writeFile(t, filepath.Join(dir, "source.go"), "package main\nfunc main() { println(2 + 2) }\n")
	writeFile(t, filepath.Join(dir, "source_test.go"), "package main\n")
	runChangedLinesGit(t, dir, "add", "source.go", "source_test.go")

	// VCS stamping runs git status for a main package. Leave a clean tracked
	// file with stale stat data so an optional refresh would rewrite the index.
	t.Setenv("GOFLAGS", "-buildvcs=true")
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")

	mod := filepath.Join(dir, "go.mod")
	old := time.Unix(1000000000, 0)

	if err := os.Chtimes(mod, old, old); err != nil {
		t.Fatal(err)
	}

	index := filepath.Join(dir, ".git", "index")

	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}

	_, err = runChangedLinesEngine(t, &RunOptions{ChangedLines: true, Incremental: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}

	after, err := os.ReadFile(index)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("Go build changed the Git index: %v", err)
	}
}
