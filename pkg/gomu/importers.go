package gomu

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// judgeByImporters runs the survivors and the uncovered mutants of verdicts
// against the tests of the other packages of their module that import theirs,
// and puts what those tests say into verdicts.
//
// Stored results keep what a package's own tests say, so verdicts taken over
// from an earlier run are judged here like new ones.
func (e *Engine) judgeByImporters(ctx context.Context, verdicts []mutation.Result, opts *RunOptions) error {
	missed := make(map[string][]int) // by package directory

	var all []int

	for i, r := range verdicts {
		if r.Status != mutation.StatusSurvived && r.Status != mutation.StatusNotCovered {
			continue
		}

		file, err := filepath.Abs(r.Mutant.FilePath)
		if err != nil {
			return fmt.Errorf("failed to resolve %s: %w", r.Mutant.FilePath, err)
		}

		missed[filepath.Dir(file)] = append(missed[filepath.Dir(file)], i)
		all = append(all, i)
	}

	var (
		modules = make(map[string]map[string][]analysis.TestPackage) // by root
		failed  = make(map[string]bool)                              // by directory
		unsure  = make(map[int]string)                               // why, by verdict
		killed  int
	)

	for _, dir := range slices.Sorted(maps.Keys(missed)) {
		root := analysis.FindModuleRoot(dir)
		if root == "" {
			continue
		}

		if _, listed := modules[root]; !listed {
			importers, err := analysis.Importers(ctx, root, buildflags.Discovery(opts.TestArgs), buildflags.GoEnv(opts.comparesWorkingTree()))
			if err != nil {
				return fmt.Errorf("failed to find the packages that import the mutated ones: %w", err)
			}

			modules[root] = importers
		}

		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return fmt.Errorf("failed to locate %s in its module: %w", dir, err)
		}

		left := missed[dir]

		for _, importer := range modules[root][rel] {
			judge := filepath.Join(root, importer.Dir)
			if len(left) == 0 || failed[judge] {
				continue
			}

			mutants := make([]mutation.Mutant, len(left))
			for j, i := range left {
				mutants[j] = verdicts[i].Mutant
			}

			if len(opts.Only) == 0 {
				fmt.Fprintf(e.stdout(), "Running the tests of %s on %d mutant(s) that a package it imports does not catch\n",
					importer.ImportPath, len(mutants))
			}

			theirs, failure, err := e.executor.RunImporter(ctx, judge, mutants, opts.Workers, opts.Timeout)
			if err != nil {
				return fmt.Errorf("mutation testing was interrupted: %w", err)
			}

			if failure != nil {
				failed[judge] = true

				e.executor.Warnf("Warning: the tests of %s do not pass without any mutation, so they judge no mutant of what it imports:\n%s\n",
					importer.ImportPath, failure.Excerpt)

				continue
			}

			for j, their := range theirs {
				switch i := left[j]; their.Status {
				case mutation.StatusKilled, mutation.StatusTimedOut:
					verdicts[i] = caughtIn(importer.ImportPath, their)
					delete(unsure, i)

					if their.Status == mutation.StatusKilled {
						killed++
					}
				case mutation.StatusSurvived:
					verdicts[i].Status = mutation.StatusSurvived
					verdicts[i].CoveredBy = slices.Concat(verdicts[i].CoveredBy, qualified(importer.ImportPath, their.CoveredBy))
				case mutation.StatusNotCovered:
				default:
					unsure[i] = fmt.Sprintf("the tests of %s could not judge it: %s", importer.ImportPath, their.Error)
				}
			}

			left = slices.DeleteFunc(left, func(i int) bool {
				return verdicts[i].Status != mutation.StatusSurvived && verdicts[i].Status != mutation.StatusNotCovered
			})
		}
	}

	// A survivor that some tests could not judge may not be one.
	for i, why := range unsure {
		verdicts[i].Status, verdicts[i].Error = mutation.StatusError, why
	}

	if killed > 0 && len(opts.Only) == 0 {
		fmt.Fprintf(e.stdout(), "%d mutant(s) that the tests of their own package miss were killed by those of a package that imports it\n", killed)
	}

	e.noteElsewhere(verdicts, all, opts.Verbose)

	return nil
}

// noteElsewhere records beside the stored verdicts of the mutants at indexes
// what the tests of importing packages added to them, so that a listing of the
// stored survivors agrees with the run.
func (e *Engine) noteElsewhere(verdicts []mutation.Result, indexes []int, verbose bool) {
	if e.store == nil {
		return
	}

	var changed []results.Entry

	for _, i := range indexes {
		verdict := verdicts[i]

		entry, ok := e.store.Lookup(verdict.Mutant.ID)
		if !ok {
			continue
		}

		var now *results.Elsewhere
		if verdict.Status != mutation.StatusError &&
			(verdict.Status != entry.Status || len(verdict.CoveredBy) != len(entry.CoveredBy)) {
			now = &results.Elsewhere{Status: verdict.Status, CoveredBy: verdict.CoveredBy}
		}

		if entry.Elsewhere != nil || now != nil {
			entry.Elsewhere = now
			changed = append(changed, entry)
		}
	}

	if len(changed) > 0 {
		e.store.Put(changed)
		e.saveStore(verbose)
	}
}

// caughtIn is the verdict with which the tests of the package importPath caught
// a mutant.
func caughtIn(importPath string, verdict mutation.Result) mutation.Result {
	verdict.KilledIn = importPath
	verdict.CoveredBy = qualified(importPath, verdict.CoveredBy)

	return verdict
}

// qualified names each of the tests with the package it is in.
func qualified(importPath string, tests []string) []string {
	out := make([]string, len(tests))
	for i, test := range tests {
		out[i] = importPath + "." + test
	}

	return out
}
