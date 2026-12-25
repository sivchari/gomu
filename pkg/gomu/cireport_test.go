package gomu

import (
	"os"
	"path/filepath"
	"reflect"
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

// The HTML report of a run lists every mutant, so CI mode must not replace it,
// and the action reads mutation-report.json whatever the format of the run,
// except for the console.
func TestInitializeCIComponents_ReportFiles(t *testing.T) {
	for output, wantJSON := range map[string]bool{formatHTML: true, formatConsole: false} {
		t.Run(output, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("CI_MODE", "")

			e := &Engine{}
			e.initializeCIComponents(&RunOptions{CIMode: true, Output: output})

			if err := e.ciReporter.Generate(&report.Summary{}, e.qualityGate); err != nil {
				t.Fatal(err)
			}

			if _, err := os.Stat("mutation-report.json"); (err == nil) != wantJSON {
				t.Errorf("JSON report written = %t, want %t", err == nil, wantJSON)
			}

			if _, err := os.Stat("mutation-report.html"); err == nil {
				t.Error("CI mode must not write its own HTML report")
			}
		})
	}
}

// The comment and mutation-report.json say what each uncaught mutant changes.
func TestJudge_DescribesForTheReportsThatSayIt(t *testing.T) {
	tests := []struct {
		name string
		opts RunOptions
		want string
	}{
		{name: "ci", opts: RunOptions{CIMode: true, Output: formatConsole}, want: "`<` became `<=`."},
		{name: "json", opts: RunOptions{Output: formatJSON}, want: "`<` became `<=`."},
		{name: "ci with json, as the action runs", opts: RunOptions{CIMode: true, Output: formatJSON}, want: "`<` became `<=`."},
		{name: "console", opts: RunOptions{Output: formatConsole}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("CI_MODE", "")

			reporter, err := report.New(tt.opts.Output)
			if err != nil {
				t.Fatal(err)
			}

			results := []mutation.Result{{
				Status: mutation.StatusSurvived,
				Mutant: mutation.Mutant{FilePath: "gone.go", Original: "<", Mutated: "<="},
			}}
			e := &Engine{reporter: reporter}

			// The gate of CI mode fails on a survivor, which is not at issue here.
			_ = e.judge(t.Context(), &report.Summary{TotalMutants: 1, Results: results},
				&outcome{results: results, mutants: 1}, &tt.opts, "", time.Now())

			if results[0].Change != tt.want {
				t.Errorf("Change = %q, want %q", results[0].Change, tt.want)
			}
		})
	}
}

// Without the source the comment has no links.
func TestInitializeGitHubIntegration_SetsTheSource(t *testing.T) {
	t.Setenv("CI_MODE", "true")
	t.Setenv("GITHUB_PR_NUMBER", "5")
	t.Setenv("GOMU_GITHUB_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "token")
	t.Setenv("GITHUB_REPOSITORY", "o/r")

	e := &Engine{}
	e.initializeGitHubIntegration(&RunOptions{})

	want := ci.NewGitHubIntegration("token", "o/r", 5)
	want.SetSource(ci.SourceFromEnv("o/r"))

	if !reflect.DeepEqual(e.github, want) {
		t.Errorf("integration = %+v, want %+v", e.github, want)
	}
}

func TestConvertToCISummary_CountsKilledFromResults(t *testing.T) {
	t.Parallel()

	got := (&Engine{}).convertToCISummary(&report.Summary{
		TotalMutants: 9, KilledMutants: 9,
		Results: []mutation.Result{{Status: mutation.StatusKilled}, {Status: mutation.StatusSurvived}},
	})

	if got.TotalMutants != 2 || got.KilledMutants != 1 || len(got.Results) != 2 {
		t.Errorf("total, killed, results = %d, %d, %d", got.TotalMutants, got.KilledMutants, len(got.Results))
	}
}

func TestInitializeGitHubIntegration_Token(t *testing.T) {
	// Leaves no token behind for the tests that follow.
	t.Cleanup(func() {
		_ = os.Setenv("GOMU_GITHUB_TOKEN", "")

		ci.HideToken()
	})

	tests := []struct {
		name   string
		own    string
		shared string
		want   string
	}{
		{name: "its own token comes first", own: "for-gomu", shared: "users-own", want: "for-gomu"},
		{name: "GITHUB_TOKEN without one", shared: "users-own", want: "users-own"},
		{name: "its own token alone", own: "for-gomu", want: "for-gomu"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CI_MODE", "true")
			t.Setenv("GITHUB_PR_NUMBER", "5")
			t.Setenv("GITHUB_REPOSITORY", "o/r")
			t.Setenv("GOMU_GITHUB_TOKEN", tt.own)
			t.Setenv("GITHUB_TOKEN", tt.shared)

			want := ci.NewGitHubIntegration(tt.want, "o/r", 5)
			want.SetSource(ci.SourceFromEnv("o/r"))

			// A process may run gomu more than once.
			for run := 1; run <= 2; run++ {
				e := &Engine{}
				e.initializeGitHubIntegration(&RunOptions{})

				if !reflect.DeepEqual(e.github, want) {
					t.Errorf("run %d does not use %q", run, tt.want)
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
