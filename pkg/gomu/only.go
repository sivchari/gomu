package gomu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// onlyIDs is the IDs a run of selected mutants was asked for, and which of
// them the current source still produces.
type onlyIDs struct {
	ids   []string
	found map[string]bool
	// leftOut says why the source produces a mutant that is not run.
	leftOut map[string]string
}

// newOnlyIDs returns the set of the given IDs. With no IDs it restricts
// nothing.
func newOnlyIDs(ids []string) *onlyIDs {
	return &onlyIDs{ids: ids, found: make(map[string]bool, len(ids)), leftOut: make(map[string]string)}
}

// keep returns the mutants of a file to run: all of them, or those whose ID
// was asked for, and remembers which of those exist.
func (o *onlyIDs) keep(generation mutation.Generation) []mutation.Mutant {
	if len(o.ids) == 0 {
		return generation.Mutants
	}

	for _, m := range generation.Ignored {
		o.leftOut[m.ID] = "a //gomu:ignore comment covers it"
	}

	for _, m := range generation.Skipped {
		o.leftOut[m.ID] = "the " + m.SkippedBy() + " rule leaves it out; --all-mutants keeps it"
	}

	kept := make([]mutation.Mutant, 0, len(o.ids))

	for _, m := range generation.Mutants {
		if slices.Contains(o.ids, m.ID) {
			o.found[m.ID] = true
			kept = append(kept, m)
		}
	}

	return kept
}

// missing returns an error naming the first requested ID that no mutant of the
// current source has. The results recorded it for code that has changed since.
func (o *onlyIDs) missing() error {
	for _, id := range o.ids {
		if why, ok := o.leftOut[id]; ok {
			return fmt.Errorf("mutant %s is not run: %s", id, why)
		}

		if !o.found[id] {
			return fmt.Errorf("mutant %s is not in the current source: its code was changed or removed after it was recorded; run `gomu run` to refresh the results", id)
		}
	}

	return nil
}

// cleanIDs trims the IDs and drops empty and repeated ones.
func cleanIDs(ids []string) []string {
	cleaned := make([]string, 0, len(ids))

	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(cleaned, id) {
			cleaned = append(cleaned, id)
		}
	}

	return cleaned
}

// runOnly runs the mutants of opts.Only afresh, without looking at the stored
// verdicts, stores only their new verdicts, and prints one line for each. The
// returned error wraps ErrMutantsRemain when one of them was not killed, and
// does not when one could not be tested.
//
// The files to analyze are the ones the store names for the IDs.
func (e *Engine) runOnly(ctx context.Context, absPath string, opts *RunOptions) error {
	root := moduleRoot(absPath)
	e.mutator.SetRoot(root)

	ids := cleanIDs(opts.Only)
	if len(ids) == 0 {
		return fmt.Errorf("--only needs at least one mutant ID")
	}

	storePath := filepath.Join(root, results.Dir, results.FileName)

	store, err := results.Open(storePath)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", storePath, err)
	}

	if len(store.Entries()) == 0 {
		return fmt.Errorf("no results found in %s: run `gomu run` first to record the mutants", storePath)
	}

	var files []string

	for _, id := range ids {
		entry, ok := store.Lookup(id)
		if !ok {
			return fmt.Errorf("unknown mutant ID %s: it is not in %s; `gomu survivors` lists the IDs of the mutants that survived", id, storePath)
		}

		if file := filepath.Join(root, filepath.FromSlash(entry.File)); !slices.Contains(files, file) {
			files = append(files, file)
		}
	}

	if _, err := e.loadBuildContext(root, opts); err != nil {
		return err
	}

	e.store = store

	// processFiles looks at opts.Only, so it gets the cleaned list.
	only := *opts
	only.Only = ids
	// The IDs are of the set the results were recorded with, so that set is
	// generated whether or not it was asked for again.
	only.AllMutants = opts.AllMutants || store.AllMutants()
	e.mutator.SetAllMutants(only.AllMutants)

	outcome, runErr := e.processFiles(ctx, files, &only, root, root, nil)
	if err := e.cleanupAndSave(opts); err != nil {
		return err
	}

	if runErr != nil {
		return runErr
	}

	err = reportOnly(os.Stdout, ids, outcome.results)

	failures := packageFailures(e.executor.Failures(), opts.Timeout)
	writePackageFailures(os.Stdout, failures)

	if failed := packagesError(failures); failed != nil {
		return failed
	}

	return err
}

// reportOnly writes one line for each of ids, in order. It returns an error
// unless all of them were killed: one wrapping ErrMutantsRemain when every one
// got a verdict.
func reportOnly(w io.Writer, ids []string, decided []mutation.Result) error {
	byID := make(map[string]mutation.Result, len(decided))
	for _, r := range decided {
		byID[r.Mutant.ID] = r
	}

	killed, failed := 0, 0

	for _, id := range ids {
		r := byID[id]

		switch r.Status {
		case mutation.StatusKilled:
			killed++
		case mutation.StatusError:
			failed++
		case mutation.StatusSurvived, mutation.StatusNotCovered, mutation.StatusTimedOut, mutation.StatusNotViable:
		}

		fmt.Fprintln(w, onlyLine(id, r))
	}

	if failed > 0 {
		return fmt.Errorf("%d of %d mutant(s) could not be tested", failed, len(ids))
	}

	if killed == len(ids) {
		return nil
	}

	return fmt.Errorf("%w: %d of %d killed", ErrMutantsRemain, killed, len(ids))
}

// onlyLine is the line that says what became of the mutant id.
func onlyLine(id string, r mutation.Result) string {
	switch r.Status {
	case mutation.StatusKilled:
		line := id + " KILLED"
		if r.KilledBy != "" {
			line += " by " + r.KilledBy
		}

		// The tests of a package that imports the mutated one.
		if r.KilledIn != "" {
			line += " in " + r.KilledIn
		}

		return line
	case mutation.StatusNotCovered:
		return id + " NOT_COVERED (no test runs this code)"
	case mutation.StatusNotViable:
		return id + " NOT_VIABLE (the mutant does not compile, so no test can kill it)"
	case mutation.StatusTimedOut:
		if r.Error == execution.ErrorMemoryLimit {
			return id + " TIMED_OUT (the tests were stopped: they held more memory than allowed; no test failed)"
		}

		return id + " TIMED_OUT (the tests did not finish; a timeout is not a kill)"
	case mutation.StatusSurvived:
		return id + " SURVIVED"
	case mutation.StatusError:
		if r.Error != "" {
			return id + " ERROR: " + r.Error
		}
	}

	return id + " ERROR: no verdict"
}
