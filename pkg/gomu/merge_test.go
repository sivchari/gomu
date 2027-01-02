package gomu

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	jsonv2 "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/shard"
)

// quietCI keeps CI mode from reaching anything outside the test.
func quietCI(t *testing.T) {
	t.Helper()

	for _, name := range []string{"CI_MODE", "GOMU_GITHUB_TOKEN", "GITHUB_TOKEN", "GITHUB_PR_NUMBER", "GITHUB_STEP_SUMMARY"} {
		t.Setenv(name, "")
	}
}

// decided returns the verdict of a mutant of file, which is relative to the
// module root as in the report of a part.
func decided(id, file string, line int, status mutation.Status) mutation.Result {
	return mutation.Result{
		Mutant: mutation.Mutant{ID: id, FilePath: file, Line: line, Column: 1, Type: "arithmetic_binary", Original: "+", Mutated: "-"},
		Status: status,
	}
}

// writeParts writes under dir, in a directory per part, the reports of a run
// with the verdicts. split[i] holds the indexes of those of part i+1.
func writeParts(t *testing.T, dir string, verdicts []mutation.Result, split [][]int, describe func(*report.Part)) {
	t.Helper()

	mutants := make([]mutation.Mutant, len(verdicts))
	for i, r := range verdicts {
		mutants[i] = r.Mutant
	}

	for i, members := range split {
		summary := &report.Summary{TotalFiles: 1, Part: &report.Part{
			Index: i + 1, Count: len(split), Gomu: "g", CodeHash: "c",
			Options: "engine=schemata tests=whole-package mutants=unified timeout=30",
			Mutants: len(mutants), MutantsHash: shard.Hash(mutants),
		}}

		for _, at := range members {
			summary.Results = append(summary.Results, verdicts[at])
		}

		if describe != nil {
			describe(summary.Part)
		}

		data, err := jsonv2.Marshal(summary, jsonopt.Write)
		if err != nil {
			t.Fatal(err)
		}

		part := filepath.Join(dir, fmt.Sprint(i+1))
		if err := os.MkdirAll(part, 0o750); err != nil {
			t.Fatal(err)
		}

		writeFile(t, filepath.Join(part, shard.ReportName), string(data))
	}
}

func mergeParts(t *testing.T, dir string, opts *MergeOptions) (string, error) {
	t.Helper()

	var err error

	out := captureStdout(t, func() { err = Merge(t.Context(), []string{dir}, opts) })

	return out, err
}

func TestMerge(t *testing.T) {
	quietCI(t)

	root := unitModule(t)
	reports, scratch := t.TempDir(), t.TempDir()
	// A file outside the module keeps the absolute name the parts report.
	outside := filepath.ToSlash(filepath.Join(t.TempDir(), "o.go"))
	writeParts(t, reports, []mutation.Result{
		decided("m1", "p/a.go", 3, mutation.StatusKilled),
		decided("m2", "p/a.go", 4, mutation.StatusSurvived),
		decided("m3", outside, 5, mutation.StatusKilled),
	}, [][]int{{0, 2}, {1}}, nil)
	t.Setenv("TMPDIR", scratch)

	// Without options there is a survivor and no gate.
	out, err := mergeParts(t, reports, nil)
	if err != nil {
		t.Fatalf("merge: %v\n%s", err, out)
	}

	if !strings.Contains(out, "Merged 2 parts: 3 mutants") || strings.Contains(out, "Combined the stored results") {
		t.Errorf("output:\n%s", out)
	}

	out, err = mergeParts(t, reports, &MergeOptions{Output: formatJSON})
	if err != nil {
		t.Fatalf("merge: %v\n%s", err, out)
	}

	inside := filepath.Join(root, "p", "a.go")
	want := map[string]string{"m1": inside, "m2": inside, "m3": outside}

	got := make(map[string]string)
	for _, r := range readReport(t).Results {
		got[r.Mutant.ID] = r.Mutant.FilePath
	}

	if !maps.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}

	if left, err := os.ReadDir(scratch); err != nil || len(left) != 0 {
		t.Errorf("the merge left %v behind (%v)", left, err)
	}
}

func TestMerge_Errors(t *testing.T) {
	unitModule(t)

	reports := t.TempDir()
	writeParts(t, reports, []mutation.Result{decided("m1", "p/a.go", 3, mutation.StatusKilled)}, [][]int{{0}, {}}, nil)

	for name, tt := range map[string]struct{ path, want string }{
		"unreadable": {filepath.Join(reports, "absent"), "failed to load the reports: cannot read "},
		"incomplete": {filepath.Join(reports, "1"), "cannot merge the reports: missing part(s) 2 of 2"},
	} {
		if out, err := mergeParts(t, tt.path, nil); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error = %v, want one with %q\n%s", name, err, tt.want, out)
		}
	}
}

// Parts without a mutant end as the run would have, according to why it had
// none.
func TestMerge_NoMutants(t *testing.T) {
	tests := map[string]struct {
		describe   func(*report.Part)
		want       string
		wantErr    error
		wantReport bool
		wantGate   bool
	}{
		"no_files":         {describe: func(p *report.Part) { p.Nothing = "no files here" }, want: "no files here"},
		"no_changed_lines": {describe: func(p *report.Part) { p.Nothing, p.ChangedLines = "no lines here", true }, want: "no lines here", wantGate: true},
		"nothing_to_say":   {want: "Merged 2 parts: 0 mutants", wantReport: true},
		"not_mutated":      {describe: func(p *report.Part) { p.Unmutated = 2 }, want: "2 file(s) could not be mutated", wantErr: ErrNothingTested, wantReport: true},
		"all_left_out":     {describe: func(p *report.Part) { p.LeftOut = 7 }, want: "all 7 mutant(s) were excluded", wantReport: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			quietCI(t)
			unitModule(t)

			reports := t.TempDir()
			writeParts(t, reports, nil, [][]int{{}, {}}, tt.describe)

			out, err := mergeParts(t, reports, &MergeOptions{Output: formatJSON, ThresholdSet: true, Threshold: 80, FailOnGate: true})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v\n%s", err, tt.wantErr, out)
			}

			if !strings.Contains(out, tt.want) {
				t.Errorf("output lacks %q:\n%s", tt.want, out)
			}

			if got := strings.Contains(out, "Quality Gate: SKIPPED"); tt.wantGate && !got {
				t.Errorf("the gate skip was not reported:\n%s", out)
			}

			if _, err := os.Stat(shard.ReportName); (err == nil) != tt.wantReport && !tt.wantGate {
				t.Errorf("report written: %v, want %v", err == nil, tt.wantReport)
			}
		})
	}
}

// putStore writes a store with the entries to dir/.gomu/results.json.
func putStore(t *testing.T, dir string, entries ...results.Entry) {
	t.Helper()

	store, err := results.Open(filepath.Join(dir, results.Dir, results.FileName))
	if err != nil {
		t.Fatal(err)
	}

	store.Put(entries)

	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
}

// storedVerdicts returns the status of every entry of the store in dir, by ID.
func storedVerdicts(t *testing.T, dir string) map[string]mutation.Status {
	t.Helper()

	store, err := results.Open(filepath.Join(dir, results.Dir, results.FileName))
	if err != nil {
		t.Fatal(err)
	}

	out := make(map[string]mutation.Status)
	for _, e := range store.Entries() {
		out[e.ID] = e.Status
	}

	return out
}

func stored(id, file string, status mutation.Status) results.Entry {
	return results.Entry{ID: id, File: file, Line: 1, Status: status}
}

// storedParts writes four parts: one without a store, one whose store cannot be
// read, and two that each hold, beside their own verdict, an older one of the
// other's mutant.
func storedParts(t *testing.T, describe func(*report.Part)) string {
	t.Helper()

	reports := t.TempDir()
	writeParts(t, reports, []mutation.Result{
		decided("m1", "p/a.go", 3, mutation.StatusKilled),
		decided("m2", "p/a.go", 4, mutation.StatusKilled),
		decided("m3", "p/a.go", 5, mutation.StatusKilled),
		decided("m4", "p/a.go", 6, mutation.StatusKilled),
	}, [][]int{{3}, {2}, {0}, {1}}, describe)

	if err := os.MkdirAll(filepath.Join(reports, "2", results.Dir, results.FileName), 0o750); err != nil {
		t.Fatal(err)
	}

	putStore(t, filepath.Join(reports, "3"), stored("m1", "p/a.go", mutation.StatusKilled), stored("m2", "p/a.go", mutation.StatusSurvived))
	putStore(t, filepath.Join(reports, "4"), stored("m1", "p/a.go", mutation.StatusSurvived), stored("m2", "p/a.go", mutation.StatusKilled))

	return reports
}

// The merged store takes verdicts from current parts. A complete historical
// report can still be merged without replacing the current store.
func TestMerge_StoredResults(t *testing.T) {
	for name, tc := range map[string]struct {
		changedLines bool
		legacy       bool
	}{
		"whole_files":   {},
		"changed_lines": {changedLines: true},
		"legacy":        {legacy: true},
	} {
		t.Run(name, func(t *testing.T) {
			quietCI(t)

			root := unitModule(t)
			reports := storedParts(t, func(p *report.Part) {
				p.ChangedLines = tc.changedLines
				if tc.legacy {
					p.Options = "engine=schemata select-tests=true mutants=unified timeout=30"
				}
			})
			putStore(t, root,
				stored("m1", "p/a.go", mutation.StatusSurvived),
				stored("m3", "p/a.go", mutation.StatusSurvived),
				stored("gone", "p/a.go", mutation.StatusKilled),
				stored("elsewhere", "q/other.go", mutation.StatusKilled))

			out, err := mergeParts(t, reports, nil)
			if err != nil {
				t.Fatalf("merge: %v\n%s", err, out)
			}

			if combined := strings.Contains(out, "Combined the stored results of 2 of 4 parts"); combined == tc.legacy {
				t.Errorf("combined stored results = %t, legacy = %t:\n%s", combined, tc.legacy, out)
			}

			want := map[string]mutation.Status{
				"m1":        mutation.StatusKilled,
				"m2":        mutation.StatusKilled,
				"m3":        mutation.StatusSurvived,
				"elsewhere": mutation.StatusKilled,
			}

			switch {
			case tc.legacy:
				want["m1"] = mutation.StatusSurvived
				delete(want, "m2")
				want["gone"] = mutation.StatusKilled
			case tc.changedLines:
				want["gone"] = mutation.StatusKilled
			}

			got := storedVerdicts(t, root)
			if !maps.Equal(got, want) {
				t.Errorf("stored = %v, want %v", got, want)
			}
		})
	}
}

// A merge that cannot store the verdicts, outside a module or where the store
// cannot be opened, still judges the run.
func TestMerge_StoreNotWritable(t *testing.T) {
	quietCI(t)

	for name, prepare := range map[string]func(t *testing.T){
		"no_module": func(t *testing.T) {
			t.Helper()
			t.Chdir(t.TempDir())
		},
		"store_is_a_file": func(t *testing.T) {
			t.Helper()
			unitModule(t)
			writeFile(t, results.Dir, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			prepare(t)

			before, err := os.ReadDir(".")
			if err != nil {
				t.Fatal(err)
			}

			out, err := mergeParts(t, storedParts(t, nil), nil)
			if err != nil || !strings.Contains(out, "Mutation Score") || strings.Contains(out, "Combined the stored results") {
				t.Errorf("merge: %v\n%s", err, out)
			}

			after, err := os.ReadDir(".")
			if err != nil {
				t.Fatal(err)
			}

			names := func(entries []os.DirEntry) []string {
				out := make([]string, len(entries))
				for i, e := range entries {
					out[i] = e.Name()
				}

				return out
			}
			if !slices.Equal(names(before), names(after)) {
				t.Errorf("the merge wrote %v, had %v", names(after), names(before))
			}
		})
	}
}

// The merged store says the tests of a package passed where the part that ran
// its mutants says so, and never where they failed in a part.
func TestMerge_PassedTests(t *testing.T) {
	quietCI(t)

	root := unitModule(t)
	reports := t.TempDir()
	writeParts(t, reports, []mutation.Result{
		decided("m1", "p/a.go", 3, mutation.StatusKilled),
		decided("m2", "q/b.go", 3, mutation.StatusKilled),
		decided("m3", "r/c.go", 3, mutation.StatusError),
	}, [][]int{{0}, {1}, {2}}, func(p *report.Part) {
		if p.Index == 3 {
			p.FailedDirs = []string{"r"}
		}
	})

	// Each part also holds what it restored from an earlier run.
	for part, passed := range map[string]map[string]string{
		"1": {"p": "new", "q": "old", "r": "new"},
		"2": {"p": "old", "q": "new"},
		"3": {},
	} {
		store, err := results.Open(filepath.Join(reports, part, results.Dir, results.FileName))
		if err != nil {
			t.Fatal(err)
		}

		for pkg, hash := range passed {
			store.SetPassed(pkg, results.Passed{Inputs: hash})
		}

		if err := store.Save(); err != nil {
			t.Fatal(err)
		}
	}

	if out, err := mergeParts(t, reports, nil); err != nil {
		t.Fatalf("merge: %v\n%s", err, out)
	}

	store, err := results.Open(filepath.Join(root, results.Dir, results.FileName))
	if err != nil {
		t.Fatal(err)
	}

	for pkg, want := range map[string]string{"p": "new", "q": "new", "r": ""} {
		if got := store.Passed(pkg).Inputs; got != want {
			t.Errorf("passed %s = %q, want %q", pkg, got, want)
		}
	}
}
