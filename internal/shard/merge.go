package shard

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

// ReportName is the name of the report a part writes, and the files that Load
// looks for in a directory.
const ReportName = "mutation-report.json"

// Report is the report of one part, as read from Path.
type Report struct {
	Path    string
	Summary *report.Summary
}

// Load reads the reports that paths name: a file is one report, and a directory
// stands for every file called ReportName in it or below.
func Load(paths []string) ([]Report, error) {
	var files []string

	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", p, err)
		}

		if !info.IsDir() {
			files = append(files, p)

			continue
		}

		before := len(files)

		err = filepath.WalkDir(p, func(file string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() == ReportName {
				files = append(files, file)
			}

			return err
		})
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", p, err)
		}

		if len(files) == before {
			return nil, fmt.Errorf("no %s in %s", ReportName, p)
		}
	}

	reports := make([]Report, len(files))

	for i, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", file, err)
		}

		var summary report.Summary
		if err := json.Unmarshal(data, &summary, jsonopt.Read); err != nil {
			return nil, fmt.Errorf("%s is not a report: %w", file, err)
		}

		reports[i] = Report{Path: file, Summary: &summary}
	}

	return reports, nil
}

// Combine returns the report of the whole run that reports are the parts of,
// and the description of that run. File names stay relative to the module root.
//
// It fails unless reports are each part of one run exactly once: a score over
// part of the mutants would look like the score of all of them.
func Combine(reports []Report) (*report.Summary, *report.Part, error) {
	if len(reports) == 0 {
		return nil, nil, errors.New("no reports to merge")
	}

	if err := checkParts(reports); err != nil {
		return nil, nil, err
	}

	whole := *reports[0].Summary.Part
	whole.Index, whole.FailedDirs = 0, nil

	sum := &report.Summary{TotalFiles: reports[0].Summary.TotalFiles}
	failed := make(map[string]bool)
	named := make(map[string]bool)

	for _, r := range reports {
		s := r.Summary

		sum.Results = append(sum.Results, s.Results...)
		sum.ReusedMutants += s.ReusedMutants
		// The parts run at once, so the slowest says how long the run took.
		sum.Duration = max(sum.Duration, s.Duration)

		for _, dir := range s.Part.FailedDirs {
			failed[dir] = true
		}

		// A package split over parts may fail in several of them.
		for _, f := range s.PackageFailures {
			if !named[f.Package] {
				named[f.Package] = true
				sum.PackageFailures = append(sum.PackageFailures, f)
			}
		}

		for _, u := range s.UnreliableTests {
			same := func(v report.UnreliableTest) bool { return v.Package == u.Package && v.Test == u.Test }
			if !slices.ContainsFunc(sum.UnreliableTests, same) {
				sum.UnreliableTests = append(sum.UnreliableTests, u)
			}
		}
	}

	if err := checkMutants(sum.Results, &whole); err != nil {
		return nil, nil, err
	}

	slices.SortStableFunc(sum.Results, func(a, b mutation.Result) int {
		return cmp.Or(
			strings.Compare(a.Mutant.FilePath, b.Mutant.FilePath),
			cmp.Compare(a.Mutant.Line, b.Mutant.Line),
			cmp.Compare(a.Mutant.Column, b.Mutant.Column),
		)
	})

	sum.ReusedMutants -= discardFailed(sum.Results, failed)

	files := make(map[string]bool)
	for _, r := range sum.Results {
		files[r.Mutant.FilePath] = true
	}

	sum.TotalMutants, sum.ProcessedFiles = len(sum.Results), len(files)

	return sum, &whole, nil
}

// checkParts says why reports are not the parts of one run, each once.
func checkParts(reports []Report) error {
	for _, r := range reports {
		if r.Summary.Part == nil {
			return fmt.Errorf("%s is not the report of a part of a run, which \"gomu run --shard i/n\" writes with n of 2 or more", r.Path)
		}
	}

	first := reports[0]
	want := first.Summary.Part
	seen := make(map[int]string, len(reports))

	for _, r := range reports {
		part := r.Summary.Part

		switch {
		case part.Count != want.Count:
			return fmt.Errorf("parts of different splits: %s is part %d/%d, %s is part %d/%d",
				first.Path, want.Index, want.Count, r.Path, part.Index, part.Count)
		case part.Index < 1 || part.Index > part.Count:
			return fmt.Errorf("%s says it is part %d/%d", r.Path, part.Index, part.Count)
		case seen[part.Index] != "":
			return fmt.Errorf("part %d/%d is given twice: %s and %s", part.Index, part.Count, seen[part.Index], r.Path)
		}

		seen[part.Index] = r.Path

		if what := differs(want, part); what != "" {
			return fmt.Errorf("%s and %s are not from the same run: %s", first.Path, r.Path, what)
		}
	}

	var missing []string

	for i := 1; i <= want.Count; i++ {
		if seen[i] == "" {
			missing = append(missing, strconv.Itoa(i))
		}
	}

	if len(missing) > 0 {
		return fmt.Errorf("missing part(s) %s of %d: did their jobs fail or upload nothing?", strings.Join(missing, ", "), want.Count)
	}

	return nil
}

// differs names the first thing that says a and b are parts of different runs,
// or "" when nothing does.
func differs(a, b *report.Part) string {
	switch {
	case a.Gomu != b.Gomu:
		return fmt.Sprintf("different gomu versions (%s and %s)", a.Gomu, b.Gomu)
	case a.Options != b.Options:
		return fmt.Sprintf("different options (%s and %s)", a.Options, b.Options)
	case !slices.Equal(a.TestArgs, b.TestArgs):
		return fmt.Sprintf("different go test flags (%q and %q)", a.TestArgs, b.TestArgs)
	case a.Commit != b.Commit:
		return fmt.Sprintf("different commits (%s and %s)", a.Commit, b.Commit)
	case a.Mutants != b.Mutants || a.MutantsHash != b.MutantsHash:
		return fmt.Sprintf("different mutants (%d and %d in all); the parts need the same code, packages and base", a.Mutants, b.Mutants)
	case a.CodeHash != b.CodeHash:
		return "the code, tests, testdata, dependencies or Go toolchain differ"
	}

	return ""
}

// checkMutants makes sure results are every mutant of the run, once.
func checkMutants(results []mutation.Result, whole *report.Part) error {
	mutants := make([]mutation.Mutant, len(results))
	for i, r := range results {
		mutants[i] = r.Mutant
	}

	if Hash(mutants) != whole.MutantsHash {
		return fmt.Errorf("the parts hold %d mutant(s) that are not the %d of the run: a report was changed or cut short",
			len(mutants), whole.Mutants)
	}

	return nil
}

// discardFailed turns the verdicts of the packages in failed into errors, as a
// run on one machine does when the tests of a package do not pass, and returns
// how many reused verdicts were among them.
func discardFailed(results []mutation.Result, failed map[string]bool) int {
	reused := 0

	for i, r := range results {
		if !failed[path.Dir(r.Mutant.FilePath)] || r.Status == mutation.StatusError {
			continue
		}

		if r.Reused {
			reused++
		}

		results[i] = mutation.Result{
			Mutant: r.Mutant,
			Status: mutation.StatusError,
			Error:  "the tests of the package did not pass without any mutation in another part",
			Engine: r.Engine,
		}
	}

	return reused
}
