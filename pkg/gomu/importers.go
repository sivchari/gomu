package gomu

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// importer is a package that imports a mutated one, as it was when the run
// started.
type importer struct {
	importPath, dir string
	// hash is analysis.PackageInputs.Whole; it is empty for a package that
	// cannot be hashed, whose answers are not taken over.
	hash string
}

// importersOf lists, for the directory of each of the mutants, the packages of
// the module in root that import its package, ordered by import path. scope is
// the directory the go command lists packages under for this run.
func (e *Engine) importersOf(opts *RunOptions, scope, root string, mutants []mutation.Mutant) map[string][]importer {
	if len(mutants) == 0 || analysis.FindModuleRoot(root) == "" {
		return nil
	}

	var (
		hasher *analysis.InputHasher
		err    error
	)

	// A run of part of the module has not listed the importers elsewhere in it.
	if scope == root {
		hasher, err = e.inputHasher(opts, scope)
	} else {
		done := e.timing.Start("list importers")
		hasher, err = analysis.NewInputHasher(root, buildflags.Discovery(opts.TestArgs),
			buildflags.GoEnv(opts.comparesWorkingTree()), optionsKey(opts))

		done()
	}

	if err != nil {
		e.executor.Warnf("Warning: cannot list the packages that import the mutated ones, so their tests judge nothing: %v\n", err)

		return nil
	}

	importers := make(map[string][]importer)

	for _, m := range mutants {
		dir := mutantDir(m)
		if _, listed := importers[dir]; listed {
			continue
		}

		importers[dir] = nil

		for _, p := range hasher.Importers(dir) {
			hash, err := hasher.PackageHash(p.Dir)
			if err != nil {
				hash = ""
			}

			importers[dir] = append(importers[dir], importer{importPath: p.ImportPath, dir: p.Dir, hash: hash})
		}
	}

	return importers
}

// mutantDir is the directory of the package of m.
func mutantDir(m mutation.Mutant) string {
	file, err := filepath.Abs(m.FilePath)
	if err != nil {
		file = m.FilePath
	}

	return filepath.Dir(file)
}

// judgeByImporters puts into verdicts what the tests of the packages that
// import theirs say of the survivors and the uncovered mutants.
//
// Stored results keep what a package's own tests say, and beside it what each
// importer answered. An importer is asked about a mutant only while no kill of
// it stands and the store has no answer of that importer as it is now.
func (e *Engine) judgeByImporters(ctx context.Context, verdicts []mutation.Result, importers map[string][]importer, opts *RunOptions, root string) error {
	// Without a list of the importers, what is stored of them stays as it is.
	if importers == nil {
		return nil
	}

	var (
		missed  = make(map[string][]int) // by package directory
		answers = make(map[int]map[string]results.Answer)
		asked   = make(map[int]bool)
		unsure  = make(map[int]string) // why, by verdict
		// A run of selected mutants runs them afresh.
		fresh = opts.Fresh || len(opts.Only) > 0
	)

	for i, r := range verdicts {
		if r.Status == mutation.StatusSurvived || r.Status == mutation.StatusNotCovered {
			dir := mutantDir(r.Mutant)
			missed[dir] = append(missed[dir], i)
			answers[i] = e.keptAnswers(r.Mutant.ID, importers[dir], fresh)
		}
	}

	// By import path. Asked first: without a dropped answer, others are asked.
	failed, err := e.recheckImporters(ctx, importers, answers, opts, root)
	if err != nil {
		return err
	}

	for _, dir := range slices.Sorted(maps.Keys(missed)) {
		for _, p := range importers[dir] {
			ask := unanswered(missed[dir], answers, p.importPath)
			if len(ask) == 0 || failed[p.importPath] {
				continue
			}

			mutants := make([]mutation.Mutant, len(ask))
			for j, i := range ask {
				mutants[j] = verdicts[i].Mutant
			}

			if len(opts.Only) == 0 {
				fmt.Fprintf(e.stdout(), "Running the tests of %s on %d mutant(s) that a package it imports does not catch\n",
					p.importPath, len(mutants))
			}

			theirs, failure, err := e.executor.RunImporter(ctx, p.dir, mutants, opts.Workers, opts.Timeout)
			if err != nil {
				return fmt.Errorf("mutation testing was interrupted: %w", err)
			}

			if failure != nil {
				failed[p.importPath] = true

				e.dropImporter(p, failure, answers, root, opts.Verbose)

				continue
			}

			e.noteImporter(p, true, root, opts.Verbose)

			for j, their := range theirs {
				i := ask[j]
				asked[i] = true

				switch their.Status {
				case mutation.StatusKilled, mutation.StatusTimedOut, mutation.StatusSurvived, mutation.StatusNotCovered:
					answers[i][p.importPath] = results.Answer{
						InputHash: p.hash,
						Status:    their.Status,
						KilledBy:  their.KilledBy,
						CoveredBy: their.CoveredBy,
						Error:     their.Error,
					}
				default:
					unsure[i] = fmt.Sprintf("the tests of %s could not judge it: %s", p.importPath, their.Error)
				}
			}

			// Kept at once, so that an interrupted run does not ask again.
			e.keepAnswers(verdicts, ask, answers, opts.Verbose)
		}
	}

	all := slices.Sorted(maps.Keys(answers))
	e.keepAnswers(verdicts, all, answers, opts.Verbose)

	killed := 0

	for _, i := range all {
		verdict := results.Combine(verdicts[i], answers[i])

		// A survivor that some tests could not judge may not be one.
		if why, ok := unsure[i]; ok && (verdict.Status == mutation.StatusSurvived || verdict.Status == mutation.StatusNotCovered) {
			verdict.Status, verdict.Error = mutation.StatusError, why
		}

		if asked[i] {
			verdict.Reused = false
		}

		if verdict.KilledIn != "" && verdict.Status == mutation.StatusKilled {
			killed++
		}

		verdicts[i] = verdict
	}

	if killed > 0 && len(opts.Only) == 0 {
		fmt.Fprintf(e.stdout(), "%d mutant(s) that the tests of their own package miss were killed by those of a package that imports it\n", killed)
	}

	return nil
}

// keptAnswers returns the answers the store has for the mutant id of the
// importers as they are now, none of them for a fresh run.
func (e *Engine) keptAnswers(id string, importers []importer, fresh bool) map[string]results.Answer {
	kept := make(map[string]results.Answer)

	if e.store == nil || fresh {
		return kept
	}

	entry, _ := e.store.Lookup(id)

	for _, p := range importers {
		if answer, ok := entry.Answers[p.importPath]; ok && p.hash != "" && answer.InputHash == p.hash {
			kept[p.importPath] = answer
		}
	}

	return kept
}

// recheckImporters runs the tests of the importers whose stored answers are to be
// taken over, unless they passed with what is there now, as is done for the
// package of a reused result. It drops those whose tests do not pass and returns
// them by import path.
func (e *Engine) recheckImporters(ctx context.Context, importers map[string][]importer, answers map[int]map[string]results.Answer, opts *RunOptions, root string) (map[string]bool, error) {
	kept := make(map[string]bool) // by import path

	for _, their := range answers {
		for importPath := range their {
			kept[importPath] = true
		}
	}

	due := make(map[string]importer) // by directory

	for _, list := range importers {
		for _, p := range list {
			if kept[p.importPath] && !e.stillPassed(opts, root, p.dir, p.hash) {
				due[p.dir] = p
			}
		}
	}

	dirs := slices.Sorted(maps.Keys(due))

	failures, err := e.executor.CheckImporters(ctx, dirs, opts.Workers, opts.Timeout)
	if err != nil {
		return nil, fmt.Errorf("mutation testing was interrupted: %w", err)
	}

	failed := make(map[string]bool)

	for _, dir := range dirs {
		p := due[dir]

		failure := failures[dir]
		if failure == nil {
			e.noteImporter(p, true, root, opts.Verbose)

			continue
		}

		failed[p.importPath] = true

		e.dropImporter(p, failure, answers, root, opts.Verbose)
	}

	return failed, nil
}

// dropImporter leaves p, whose tests do not pass, out of the run: nothing it
// answered counts.
func (e *Engine) dropImporter(p importer, failure *execution.PackageFailure, answers map[int]map[string]results.Answer, root string, verbose bool) {
	e.executor.Warnf("Warning: the tests of %s do not pass without any mutation, so they judge no mutant of what it imports:\n%s\n",
		p.importPath, failure.Excerpt)

	for _, their := range answers {
		delete(their, p.importPath)
	}

	e.noteImporter(p, false, root, verbose)
}

// noteImporter records in the store whether the tests of p passed, as notePassed
// does for a mutated package.
func (e *Engine) noteImporter(p importer, passed bool, root string, verbose bool) {
	run := &packageRun{dir: p.dir}
	if passed {
		run.inputs = &analysis.PackageInputs{Whole: p.hash}
	}

	if e.notePassed(run, root) {
		e.saveStore(verbose)
	}
}

// unanswered returns those of indexes whose mutant the importer has to be asked
// about: no kill stands and it has not answered.
func unanswered(indexes []int, answers map[int]map[string]results.Answer, importPath string) []int {
	var ask []int

	for _, i := range indexes {
		if _, answered := answers[i][importPath]; answered {
			continue
		}

		caught := false
		for _, answer := range answers[i] {
			caught = caught || answer.Caught()
		}

		if !caught {
			ask = append(ask, i)
		}
	}

	return ask
}

// keepAnswers stores beside the verdicts of the mutants at indexes what their
// importers answered, in place of what was there.
func (e *Engine) keepAnswers(verdicts []mutation.Result, indexes []int, answers map[int]map[string]results.Answer, verbose bool) {
	if e.store == nil {
		return
	}

	var changed []results.Entry

	for _, i := range indexes {
		entry, ok := e.store.Lookup(verdicts[i].Mutant.ID)
		if !ok {
			continue
		}

		var now map[string]results.Answer
		if len(answers[i]) > 0 {
			now = maps.Clone(answers[i])
		}

		if !reflect.DeepEqual(entry.Answers, now) {
			entry.Answers = now
			changed = append(changed, entry)
		}
	}

	if len(changed) > 0 {
		e.store.Put(changed)
		e.saveStore(verbose)
	}
}

// withAnswers gives the entries of mutants that are stored again the answers of
// importers the store has for them: each holds by its importer's own hash,
// whatever made the verdict be decided again.
func (e *Engine) withAnswers(entries []results.Entry) []results.Entry {
	for i := range entries {
		if old, ok := e.store.Lookup(entries[i].ID); ok {
			entries[i].Answers = old.Answers
		}
	}

	return entries
}
