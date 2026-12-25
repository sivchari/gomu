package gomu

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/shard"
)

// selected is what a run that selects no mutant says, in these tests.
const selected = "nothing selected"

// unitModule writes a module with one package and enters it. Nothing in it is
// built: the tests that use it only list and hash it.
func unitModule(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}

	t.Chdir(dir)

	if err := os.Mkdir("p", 0o750); err != nil {
		t.Fatal(err)
	}

	writeFile(t, "go.mod", "module example.com/unit\n\ngo 1.22\n")
	writeFile(t, "p/a.go", "package p\n\nfunc Double(x int) int { return x * 2 }\n")
	writeFile(t, "p/a_test.go", "package p\n")

	return dir
}

func unitEngine(t *testing.T, opts *RunOptions) *Engine {
	t.Helper()

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = engine.executor.Close() })

	return engine
}

// numbered returns n mutants of file in the module in root.
func numbered(root, file string, n int) []mutation.Mutant {
	out := make([]mutation.Mutant, n)
	for i := range out {
		out[i] = mutation.Mutant{ID: fmt.Sprintf("%s-%d", file, i), FilePath: filepath.Join(root, file), StartOffset: i, Line: i + 1}
	}

	return out
}

func TestTakePart(t *testing.T) {
	root := unitModule(t)
	all := slices.Concat(numbered(root, "p/a.go", 40), numbered(root, "p/b.go", 40))
	assigned := shard.Assign(relativeMutants(root, all), 2)

	for index := 1; index <= 2; index++ {
		opts := &RunOptions{ShardIndex: index, ShardCount: 2}
		engine := unitEngine(t, opts)

		var out bytes.Buffer

		engine.out = &out
		perFile := [][]mutation.Mutant{all[:40], all[40:]}

		part := engine.takePart(perFile, opts, root, root, 1, 2)
		if part == nil || part.Index != index || part.Mutants != len(all) || part.Unmutated != 1 || part.LeftOut != 2 {
			t.Fatalf("part %d: %+v", index, part)
		}

		var want []string

		for i, m := range all {
			if assigned[i] == index-1 {
				want = append(want, m.ID)
			}
		}

		var got []string
		for _, m := range slices.Concat(perFile...) {
			got = append(got, m.ID)
		}

		if !slices.Equal(got, want) {
			t.Errorf("part %d runs %v, want %v", index, got, want)
		}

		if line := fmt.Sprintf("Part %d of 2: 40 of 80 mutants", index); !strings.Contains(out.String(), line) {
			t.Errorf("output %q lacks %q", out.String(), line)
		}
	}

	whole := [][]mutation.Mutant{all}
	if part := unitEngine(t, &RunOptions{}).takePart(whole, &RunOptions{}, root, root, 0, 0); part != nil || len(whole[0]) != len(all) {
		t.Errorf("a whole run: part %+v, %d mutants", part, len(whole[0]))
	}
}

// What a part says about the run changes with everything that parts have to
// agree on.
func TestDescribeRun(t *testing.T) {
	root := unitModule(t)
	runChangedLinesGit(t, root, "init", "-b", "main")
	runChangedLinesGit(t, root, "add", ".")
	runChangedLinesGit(t, root, "-c", "user.email=t@example.com", "-c", "user.name=T", "-c", "commit.gpgsign=false", "commit", "-m", "base")

	mutants := numbered(root, "p/a.go", 2)
	opts := &RunOptions{ShardIndex: 1, ShardCount: 2, Timeout: 30}
	engine := unitEngine(t, opts)
	describe := func(o *RunOptions) *report.Part {
		engine.hasher = nil

		return engine.describeRun(o, root, root, mutants)
	}

	first := describe(opts)
	if head := runChangedLinesGit(t, root, "rev-parse", "HEAD"); first.Commit != head {
		t.Errorf("commit = %q, want %q", first.Commit, head)
	}

	if want := "engine=schemata select-tests=true all-mutants=false timeout=30"; first.Options != want {
		t.Errorf("options = %q, want %q", first.Options, want)
	}

	other := *opts
	other.Engine, other.NoTestSelection, other.AllMutants = string(execution.ModeOverlay), true, true

	if got, want := describe(&other).Options, "engine=overlay select-tests=false all-mutants=true timeout=30"; got != want {
		t.Errorf("options = %q, want %q", got, want)
	}

	if again := describe(opts); again.CodeHash != first.CodeHash || again.MutantsHash != first.MutantsHash {
		t.Errorf("the same code is described differently: %+v and %+v", first, again)
	}

	last := first.CodeHash

	for _, file := range []string{"p/a_test.go", "p/a.go"} {
		writeFile(t, file, "package p\n\nvar changed = 1\n")

		now := describe(opts).CodeHash
		if now == last {
			t.Errorf("a change of %s does not change the code hash", file)
		}

		last = now
	}
}

// Code that cannot be hashed leaves a part described all the same, for the
// commit and the mutants to tell runs apart.
func TestDescribeRun_Unhashable(t *testing.T) {
	root := unitModule(t)
	opts := &RunOptions{ShardIndex: 1, ShardCount: 2}
	engine := unitEngine(t, opts)

	for name, prepare := range map[string]func() []mutation.Mutant{
		"no_such_package": func() []mutation.Mutant { return numbered(root, "absent/a.go", 1) },
		"no_package_listed": func() []mutation.Mutant {
			writeFile(t, "go.mod", "not a go.mod\n")

			return numbered(root, "p/a.go", 1)
		},
	} {
		engine.hasher = nil

		mutants := prepare()
		if part := engine.describeRun(opts, root, root, mutants); part.CodeHash == "" || part.Mutants != 1 {
			t.Errorf("%s: %+v", name, part)
		}
	}
}

func TestConcludePart(t *testing.T) {
	survivor := func(root string) []mutation.Result {
		r := decided("m1", filepath.Join(root, "p", "a.go"), 3, mutation.StatusSurvived)

		return []mutation.Result{r}
	}

	const next = "Not caught by the tests"

	tests := map[string]struct {
		opts    RunOptions
		results bool
		// mutants is how many the whole run has.
		mutants      int
		want, absent []string
		nothing      bool
		file         string
	}{
		"console":             {results: true, mutants: 1, want: []string{next, "Mutation Score"}},
		"console_named":       {opts: RunOptions{Output: formatConsole}, results: true, mutants: 1, want: []string{next}},
		"json":                {opts: RunOptions{Output: formatJSON}, results: true, mutants: 1, absent: []string{next, "Mutation Score"}},
		"text":                {opts: RunOptions{Output: "text"}, results: true, mutants: 1, absent: []string{next}, file: "mutation-report.txt"},
		"empty_part":          {mutants: 5, want: []string{"Part 2 of 2 has no mutant to run"}, absent: []string{"Mutation Score", "nothing selected"}},
		"empty_changed_part":  {opts: RunOptions{ChangedLines: true}, mutants: 5, want: []string{"has no mutant to run"}, absent: []string{"nothing selected"}},
		"nothing_selected":    {opts: RunOptions{ChangedLines: true}, want: []string{"nothing selected"}, absent: []string{"has no mutant"}, nothing: true},
		"nothing_in_any_file": {want: []string{"has no mutant to run"}, absent: []string{"nothing selected"}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			root := unitModule(t)
			opts := tt.opts
			opts.ShardIndex, opts.ShardCount = 2, 2
			engine := unitEngine(t, &opts)
			engine.nothingSelected = selected

			summary := &report.Summary{}
			if tt.results {
				summary.Results, summary.TotalMutants = survivor(root), 1
			}

			part := &report.Part{Index: 2, Count: 2, Mutants: tt.mutants}

			var err error

			out := captureStdout(t, func() { err = engine.concludePart(summary, part, nil, &opts, root) })
			if err != nil {
				t.Fatalf("conclude: %v\n%s", err, out)
			}

			for _, s := range append(tt.want, "Part 2 of 2: the threshold") {
				if !strings.Contains(out, s) {
					t.Errorf("output lacks %q:\n%s", s, out)
				}
			}

			for _, s := range tt.absent {
				if strings.Contains(out, s) {
					t.Errorf("output has %q:\n%s", s, out)
				}
			}

			written := readReport(t)
			if (written.Part.Nothing != "") != tt.nothing {
				t.Errorf("nothing = %q", written.Part.Nothing)
			}

			if tt.results {
				if got := written.Results[0].Mutant.FilePath; got != "p/a.go" {
					t.Errorf("file in the report = %q, want it relative to the module", got)
				}

				// The run goes on to use its own, absolute names.
				if !filepath.IsAbs(summary.Results[0].Mutant.FilePath) {
					t.Errorf("the summary was changed: %q", summary.Results[0].Mutant.FilePath)
				}
			}

			if tt.file != "" {
				if _, err := os.Stat(tt.file); err != nil {
					t.Errorf("%s was not written: %v", tt.file, err)
				}
			}
		})
	}
}

// A part whose packages fail their tests ends in an error and says which, for
// the merge to discard their verdicts in every part.
func TestConcludePart_FailedPackages(t *testing.T) {
	root := unitModule(t)
	opts := &RunOptions{ShardIndex: 1, ShardCount: 2, Output: formatJSON}
	engine := unitEngine(t, opts)
	summary := &report.Summary{PackageFailures: []report.PackageFailure{{Package: "./p", Reason: "tests fail"}}}
	failures := []execution.PackageFailure{{Dir: filepath.Join(root, "p")}}

	var err error

	out := captureStdout(t, func() {
		err = engine.concludePart(summary, &report.Part{Index: 1, Count: 2}, failures, opts, root)
	})
	if err == nil || !strings.Contains(err.Error(), "./p") {
		t.Errorf("error = %v, want one naming ./p", err)
	}

	if !strings.Contains(out, "Tests do not pass") {
		t.Errorf("output:\n%s", out)
	}

	if got := readReport(t).Part.FailedDirs; !slices.Equal(got, []string{"p"}) {
		t.Errorf("failed dirs = %v", got)
	}
}

// A part that cannot write its reports must not look as if it had.
func TestConcludePart_ReportNotWritable(t *testing.T) {
	for output, blocked := range map[string]string{formatConsole: shard.ReportName, "text": "mutation-report.txt"} {
		t.Run(output, func(t *testing.T) {
			root := unitModule(t)
			opts := &RunOptions{ShardIndex: 1, ShardCount: 2, Output: output}
			engine := unitEngine(t, opts)
			summary := &report.Summary{Results: []mutation.Result{decided("m1", filepath.Join(root, "p", "a.go"), 3, mutation.StatusKilled)}}

			if err := os.Mkdir(blocked, 0o750); err != nil {
				t.Fatal(err)
			}

			var err error

			out := captureStdout(t, func() {
				err = engine.concludePart(summary, &report.Part{Index: 1, Count: 2, Mutants: 1}, nil, opts, root)
			})
			if err == nil {
				t.Errorf("no error with %s in the way:\n%s", blocked, out)
			}
		})
	}
}

func TestNoFilesPart(t *testing.T) {
	for name, tt := range map[string]struct {
		changedLines bool
		want         string
	}{
		"no_files":         {want: "No files to mutate"},
		"no_changed_lines": {changedLines: true, want: "nothing selected"},
	} {
		t.Run(name, func(t *testing.T) {
			root := unitModule(t)
			opts := &RunOptions{ShardIndex: 1, ShardCount: 2, ChangedLines: tt.changedLines}
			engine := unitEngine(t, opts)
			engine.nothingSelected = selected

			var err error

			out := captureStdout(t, func() { err = engine.noFilesPart(opts, root, 3) })
			if err != nil || !strings.Contains(out, tt.want) || !strings.Contains(out, "Part 1 of 2: the threshold") {
				t.Fatalf("error = %v, output:\n%s", err, out)
			}

			written := readReport(t)
			if written.Part == nil || written.Part.Nothing != tt.want || written.Part.Mutants != 0 || written.TotalFiles != 3 {
				t.Errorf("report: %+v, part %+v", written, written.Part)
			}

			if err := os.Remove(shard.ReportName); err != nil {
				t.Fatal(err)
			}

			if err := os.Mkdir(shard.ReportName, 0o750); err != nil {
				t.Fatal(err)
			}

			out = captureStdout(t, func() { err = engine.noFilesPart(opts, root, 3) })
			if err == nil {
				t.Errorf("no error although the report cannot be written:\n%s", out)
			}
		})
	}
}

// Only a run of whole files may drop what is stored for their mutants: a part,
// like any run of some of them, adds to it.
func TestStorePackage_AndRefreshReused(t *testing.T) {
	const (
		kept  = "m1 at 1"
		moved = "m1 at 9"
		other = "other at 1"
	)

	tests := map[string]struct {
		partial, sharded bool
		pending          int
		unhashed         bool
		// refreshed and stored are what the store on disk holds after
		// refreshReused and after storePackage.
		refreshed, stored []string
	}{
		"whole":         {refreshed: []string{moved}, stored: []string{moved}},
		"part":          {partial: true, sharded: true, refreshed: []string{moved, other}, stored: []string{moved, other}},
		"some_mutants":  {partial: true, refreshed: []string{kept, other}, stored: []string{moved, other}},
		"still_running": {pending: 1, refreshed: []string{kept, other}, stored: []string{moved}},
		"not_hashed":    {unhashed: true, refreshed: []string{kept, other}, stored: []string{kept, other}},
	}

	for name, tt := range tests {
		for _, method := range []string{"refreshReused", "storePackage"} {
			t.Run(name+"/"+method, func(t *testing.T) {
				root := unitModule(t)
				putStore(t, root, stored("m1", "p/a.go", mutation.StatusKilled), stored("other", "p/a.go", mutation.StatusKilled))

				engine := unitEngine(t, &RunOptions{})
				engine.openStore(root)

				p := &packageRun{files: []string{"p/a.go"}, members: []int{0}, inputs: sampleInputs(), pending: tt.pending}
				if tt.unhashed {
					p.inputs = nil
				}

				plan := &reusePlan{
					mutants:  []mutation.Mutant{{ID: "m1", FilePath: filepath.Join(root, "p", "a.go"), Line: 9}},
					results:  make([]mutation.Result, 1),
					kept:     map[int]results.Entry{0: stored("m1", "p/a.go", mutation.StatusKilled)},
					packages: []*packageRun{p},
					partial:  tt.partial,
					sharded:  tt.sharded,
				}

				want := tt.refreshed

				if method == "refreshReused" {
					engine.refreshReused(plan, root, false)
				} else {
					want = tt.stored

					engine.storePackage(p, plan, root, false)
				}

				store, err := results.Open(filepath.Join(root, results.Dir, results.FileName))
				if err != nil {
					t.Fatal(err)
				}

				var got []string
				for _, e := range store.Entries() {
					got = append(got, fmt.Sprintf("%s at %d", e.ID, e.Line))
				}

				slices.Sort(got)

				if !slices.Equal(got, want) {
					t.Errorf("stored = %v, want %v", got, want)
				}
			})
		}
	}

	// Without a store there is nothing to do.
	engine := &Engine{}
	engine.refreshReused(&reusePlan{packages: []*packageRun{{inputs: sampleInputs()}}}, "", false)
	engine.refreshReused(&reusePlan{packages: []*packageRun{{inputs: sampleInputs()}}, partial: true}, "", false)
	engine.storePackage(&packageRun{inputs: sampleInputs()}, &reusePlan{}, "", false)
}

func TestPlanReuse_WhatTheRunCovers(t *testing.T) {
	root := unitModule(t)
	engine := unitEngine(t, &RunOptions{})
	mutants := numbered(root, "p/a.go", 1)

	tests := map[string]struct {
		opts             RunOptions
		partial, sharded bool
		// before and after are which mutant set the store is said to be of.
		before, after bool
	}{
		"whole_all":       {opts: RunOptions{AllMutants: true}, after: true},
		"whole_minimal":   {before: true},
		"named":           {opts: RunOptions{Only: []string{"x"}}, partial: true, before: true, after: true},
		"named_all":       {opts: RunOptions{Only: []string{"x"}, AllMutants: true}, partial: true},
		"changed_minimal": {opts: RunOptions{ChangedLines: true}, partial: true, before: true, after: true},
		"changed_all":     {opts: RunOptions{ChangedLines: true, AllMutants: true}, partial: true, after: true},
		"part":            {opts: RunOptions{ShardIndex: 1, ShardCount: 2}, partial: true, sharded: true, before: true},
		"changed_part":    {opts: RunOptions{ShardIndex: 1, ShardCount: 2, ChangedLines: true}, partial: true, sharded: true, before: true, after: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			store, err := results.Open(filepath.Join(t.TempDir(), results.FileName))
			if err != nil {
				t.Fatal(err)
			}

			store.SetAllMutants(tt.before)
			engine.store = store

			plan := engine.planReuse(mutants, &tt.opts, root, root)
			if plan.partial != tt.partial || plan.sharded != tt.sharded || store.AllMutants() != tt.after {
				t.Errorf("partial %v, sharded %v, all mutants %v", plan.partial, plan.sharded, store.AllMutants())
			}

			engine.store = nil
			engine.planReuse(mutants, &tt.opts, root, root)
		})
	}
}

// The dry run of a part that has none of the changed mutants must not say that
// the changes have none.
func TestDryRun_EmptyPart(t *testing.T) {
	root := unitModule(t)
	file := filepath.Join(root, "p", "a.go")
	opts := &RunOptions{ShardIndex: 2, ShardCount: 2, ChangedLines: true}
	engine := unitEngine(t, opts)
	engine.nothingSelected = selected

	var out bytes.Buffer

	ranges := map[string][]analysis.LineRange{file: {{Start: 3, End: 3}}}
	if err := engine.dryRun(&out, root, []string{file}, opts, ranges); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), "Part 2 of 2: 0 of ") || strings.Contains(out.String(), "nothing selected") {
		t.Errorf("output:\n%s", out.String())
	}
}
