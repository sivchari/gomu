package gomu

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/shard"
)

// MergeOptions configures Merge. The fields mean what they mean in RunOptions.
type MergeOptions struct {
	Output       string
	Threshold    float64
	ThresholdSet bool
	FailOnGate   bool
	CIMode       bool
	Verbose      bool
}

// Merge combines the reports of the parts of one run (see RunOptions.ShardCount)
// and ends like that run would have on one machine: it writes the report,
// enforces the threshold and, in CI mode, comments on the pull request. Each of
// paths is a report, or a directory that holds mutation-report.json files.
//
// It fails unless every part of one run is there exactly once.
//
// A report from the current verdict policy can store its part's verdicts in
// the working directory's module when .gomu/results.json is beside it.
func Merge(ctx context.Context, paths []string, opts *MergeOptions) error {
	if opts == nil {
		opts = &MergeOptions{}
	}

	reports, err := shard.Load(paths)
	if err != nil {
		return fmt.Errorf("failed to load the reports: %w", err)
	}

	summary, whole, err := shard.Combine(reports)
	if err != nil {
		return fmt.Errorf("cannot merge the reports: %w", err)
	}

	runOpts := &RunOptions{
		Output:       opts.Output,
		Threshold:    opts.Threshold,
		ThresholdSet: opts.ThresholdSet,
		FailOnGate:   opts.FailOnGate,
		CIMode:       opts.CIMode,
		Verbose:      opts.Verbose,
		ChangedLines: whole.ChangedLines,
		TestArgs:     whole.TestArgs,
		Incremental:  true,
	}

	engine, err := NewEngine(runOpts)
	if err != nil {
		return err
	}

	// Nothing is run, so there is only the scratch directory to remove.
	defer func() { _ = engine.executor.Close() }()

	fmt.Printf("Merged %d parts: %s mutants\n", len(reports), groupDigits(len(summary.Results)))

	root := ""
	if wd, err := os.Getwd(); err == nil {
		root = analysis.FindModuleRoot(wd)
	}

	if root != "" {
		rebase(summary, root)
		engine.combineStores(root, reports, summary, runOpts)
	}

	// Set only where the run has no mutant.
	if whole.Nothing != "" {
		fmt.Println(whole.Nothing)

		if !whole.ChangedLines {
			return nil
		}

		return engine.handleCIWorkflow(ctx, summary, runOpts)
	}

	return engine.judge(ctx, summary, &outcome{
		results:   summary.Results,
		mutants:   len(summary.Results),
		unmutated: whole.Unmutated,
		leftOut:   whole.LeftOut,
	}, runOpts, root, time.Now())
}

// combineStores stores in the module in root the verdicts that lie beside the
// reports of the parts. Each part is the authority on the mutants it ran.
func (e *Engine) combineStores(root string, reports []shard.Report, summary *report.Summary, opts *RunOptions) {
	part := reports[0].Summary.Part
	options := strings.Fields(part.Options)

	if !slices.Contains(options, verdictPolicyOption) {
		return
	}

	combined := 0

	for _, r := range reports {
		path := filepath.Join(filepath.Dir(r.Path), results.Dir, results.FileName)
		if _, err := os.Stat(path); err != nil {
			continue
		}

		part, err := results.Open(path)
		if err != nil {
			log.Printf("Warning: the stored results in %s are left out: %v", path, err)

			continue
		}

		if e.store == nil {
			e.openStore(root)
		}

		if e.store == nil {
			return
		}

		own := make([]string, len(r.Summary.Results))
		ownDirs := make([]string, len(r.Summary.Results))

		for i, result := range r.Summary.Results {
			own[i] = result.Mutant.ID
			ownDirs[i] = filepath.ToSlash(filepath.Dir(results.Relative(root, result.Mutant.FilePath)))
		}

		e.store.Adopt(part, own)
		e.store.AdoptPassed(part, ownDirs)

		combined++
	}

	if combined == 0 {
		return
	}

	// Tests that failed in one part did not pass, whatever another saw.
	for _, r := range reports {
		for _, dir := range r.Summary.Part.FailedDirs {
			e.store.SetPassed(dir, results.Passed{})
		}
	}

	// Only a whole-file run of the current policy determines which current IDs are obsolete.
	if !part.ChangedLines && slices.Contains(options, mutationPolicyOption) {
		current := make(map[string][]mutation.Mutant)

		for _, r := range summary.Results {
			file := results.Relative(root, r.Mutant.FilePath)
			current[file] = append(current[file], r.Mutant)
		}

		e.dropOutdated(current, opts.Verbose)
	}

	e.saveStore(opts.Verbose)

	fmt.Printf("Combined the stored results of %d of %d parts into %s\n", combined, len(reports), filepath.Join(results.Dir, results.FileName))
}
