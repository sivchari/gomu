package gomu

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/ci"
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
		{Status: mutation.StatusTimedOut, Mutant: mutant},
		{Status: mutation.StatusError, Mutant: mutant},
		{Status: mutation.StatusNotViable, Mutant: mutant},
	}

	describeUndetected(results)

	for i, want := range []string{"`x < 1` became `x <= 1`.", "`x < 1` became `x <= 1`.", "", "`<` became `<=`.", "", "", ""} {
		if results[i].Change != want {
			t.Errorf("results[%d].Change = %q, want %q", i, results[i].Change, want)
		}
	}
}

func TestJudge_ReportFilesAndGate(t *testing.T) {
	tests := []struct {
		name      string
		format    string
		threshold bool
		fail      bool
		wantJSON  bool
		hideHint  bool
	}{
		{name: "console", format: formatConsole, hideHint: true},
		{name: "console gated", format: formatConsole, threshold: true, fail: true, hideHint: true},
		{name: "json", format: formatJSON, wantJSON: true},
		{name: "json gated", format: formatJSON, threshold: true, fail: true, wantJSON: true},
		{name: "html", format: formatHTML, hideHint: true},
		{name: "html gated", format: formatHTML, threshold: true, wantJSON: true},
		{name: "text gated", format: "text", threshold: true, wantJSON: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			quietCI(t)
			t.Setenv("CI_MODE", "true")

			reporter, err := report.New(tt.format)
			if err != nil {
				t.Fatal(err)
			}

			results := []mutation.Result{{
				Status: mutation.StatusSurvived,
				Mutant: mutation.Mutant{FilePath: "gone.go", Original: "<", Mutated: "<="},
			}}
			e := &Engine{reporter: reporter}
			summary := &report.Summary{TotalMutants: 1, Results: results}
			opts := &RunOptions{Output: tt.format, ThresholdSet: tt.threshold, Threshold: 80, FailOnGate: tt.fail}

			out := captureStdout(t, func() {
				err = e.judge(t.Context(), summary, &outcome{results: results, mutants: 1}, opts, "", time.Now())
			})

			var wantErr error
			if tt.fail {
				wantErr = ErrQualityGate
			}

			if !errors.Is(err, wantErr) {
				t.Errorf("error = %v, want %v", err, wantErr)
			}

			wantLines := 0
			if tt.threshold {
				wantLines = 1
			}

			if got := strings.Count(out, "Quality Gate: FAILED"); got != wantLines {
				t.Errorf("quality gate lines = %d, want %d:\n%s", got, wantLines, out)
			}

			wantChange := "`<` became `<=`."
			if tt.hideHint {
				wantChange = ""
			}

			if results[0].Change != wantChange {
				t.Errorf("Change = %q, want %q", results[0].Change, wantChange)
			}

			for _, format := range []string{formatHTML, "text"} {
				extension := format
				if format == "text" {
					extension = "txt"
				}

				info, err := os.Stat("mutation-report." + extension)
				if tt.format == format && (err != nil || info.Size() == 0) {
					t.Errorf("%s report absent or empty: %v", format, err)
				} else if tt.format != format && !os.IsNotExist(err) {
					t.Errorf("unexpected %s report: %v", format, err)
				}
			}

			data, err := os.ReadFile("mutation-report.json")
			if !tt.wantJSON {
				if !os.IsNotExist(err) {
					t.Errorf("unexpected JSON report: %v", err)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			var doc struct {
				Score    *float64 `json:"mutationScore"`
				Gate     *bool    `json:"qualityGatePassed"`
				Reason   string   `json:"qualityGateReason"`
				Survived int      `json:"survivedMutants"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}

			if doc.Score == nil || *doc.Score != 0 || doc.Survived != 1 {
				t.Errorf("report missing score or survived count: %s", data)
			}

			if tt.threshold {
				if doc.Gate == nil || *doc.Gate || !strings.Contains(doc.Reason, "threshold of 80.0%") {
					t.Errorf("report missing failed gate: %s", data)
				}
			} else if doc.Gate != nil || doc.Reason != "" {
				t.Errorf("report has an unrequested gate: %s", data)
			}
		})
	}
}

func TestGitHubFromEnv_RequiresDedicatedTokenAndPullRequest(t *testing.T) {
	t.Cleanup(func() {
		_ = os.Setenv(ci.TokenEnv, "")
		ci.HideToken()
	})

	for _, tt := range []struct {
		name, token, repo, pr string
		want                  bool
	}{
		{name: "dedicated token", token: "for-gomu", repo: "o/r", pr: "5", want: true},
		{name: "only shared token", repo: "o/r", pr: "5"},
		{name: "missing repository", token: "for-gomu", pr: "5"},
		{name: "invalid repository", token: "for-gomu", repo: "o/r/issues", pr: "5"},
		{name: "missing PR", token: "for-gomu", repo: "o/r"},
		{name: "invalid PR", token: "for-gomu", repo: "o/r", pr: "0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CI_MODE", "")
			t.Setenv("GITHUB_PR_NUMBER", tt.pr)
			t.Setenv("GITHUB_REPOSITORY", tt.repo)
			t.Setenv(ci.TokenEnv, tt.token)
			t.Setenv("GITHUB_TOKEN", "users-own")

			var want *ci.GitHubIntegration
			if tt.want {
				want = ci.NewGitHubIntegration(tt.token, tt.repo, 5)
				want.SetSource(ci.SourceFromEnv(tt.repo))
			}

			for run := 1; run <= 2; run++ {
				if got := ci.GitHubFromEnv(); !reflect.DeepEqual(got, want) {
					t.Errorf("run %d: integration present = %t, want %t", run, got != nil, want != nil)
				}
			}
		})
	}
}

// A program that uses this package may set the token at any time.
func TestNewEngine_HidesGomuToken(t *testing.T) {
	t.Setenv("GOMU_GITHUB_TOKEN", "for-gomu")

	if _, err := NewEngine(nil); err != nil {
		t.Fatal(err)
	}

	if _, ok := os.LookupEnv("GOMU_GITHUB_TOKEN"); ok {
		t.Error("GOMU_GITHUB_TOKEN is still in the environment, for what gomu starts to inherit")
	}
}
