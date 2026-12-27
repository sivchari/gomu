package gomu

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/shard"
)

// sharded reports whether the run is one part of several.
func (o *RunOptions) sharded() bool { return o.ShardCount > 1 }

// relativeMutants returns mutants with their file names relative to root, with
// slashes, which is what machines that check the module out elsewhere agree on.
func relativeMutants(root string, mutants []mutation.Mutant) []mutation.Mutant {
	out := slices.Clone(mutants)
	for i := range out {
		out[i].FilePath = results.Relative(root, out[i].FilePath)
	}

	return out
}

// keepPart leaves in perFile, which holds every mutant of the run, only those
// of the run's part.
func keepPart(perFile [][]mutation.Mutant, opts *RunOptions, root string) {
	at := shard.Assign(relativeMutants(root, slices.Concat(perFile...)), opts.ShardCount)
	n := 0

	for i, mutants := range perFile {
		var kept []mutation.Mutant

		for _, m := range mutants {
			if at[n] == opts.ShardIndex-1 {
				kept = append(kept, m)
			}

			n++
		}

		perFile[i] = kept
	}
}

// partSize is the line that says how much of the run a part is.
func partSize(opts *RunOptions, mutants, whole int) string {
	return fmt.Sprintf("Part %d of %d: %s of %s mutants", opts.ShardIndex, opts.ShardCount, groupDigits(mutants), groupDigits(whole))
}

// takePart leaves in perFile, which holds every mutant of the run, only those of
// the run's part, and returns what the part's report says about the whole run.
// It returns nil, and leaves perFile as it is, where the run is not a part.
func (e *Engine) takePart(perFile [][]mutation.Mutant, opts *RunOptions, scope, root string, unmutated, leftOut int) *report.Part {
	if !opts.sharded() {
		return nil
	}

	all := slices.Concat(perFile...)
	part := e.describeRun(opts, scope, root, all)
	part.Unmutated, part.LeftOut = unmutated, leftOut

	keepPart(perFile, opts, root)

	size := partSize(opts, len(slices.Concat(perFile...)), len(all))

	e.progress.print(func() { fmt.Fprintln(e.stdout(), size) })

	return part
}

// describeRun returns what the report of a part says about the whole run, which
// has the mutants given. scope is the directory the go command lists packages
// under.
func (e *Engine) describeRun(opts *RunOptions, scope, root string, mutants []mutation.Mutant) *report.Part {
	relative := relativeMutants(root, mutants)

	engine := opts.Engine
	if engine == "" {
		engine = string(execution.ModeSchemata)
	}

	return &report.Part{
		Index:        opts.ShardIndex,
		Count:        opts.ShardCount,
		Gomu:         results.ToolVersion(),
		Commit:       analysis.NewGitIntegration(root).Head(),
		Options:      fmt.Sprintf("engine=%s select-tests=%t all-mutants=%t timeout=%d", engine, !opts.NoTestSelection, opts.AllMutants, opts.Timeout),
		TestArgs:     opts.TestArgs,
		Mutants:      len(relative),
		MutantsHash:  shard.Hash(relative),
		CodeHash:     e.codeHash(opts, scope, root, mutants),
		ChangedLines: opts.ChangedLines,
		AllMutants:   opts.AllMutants,
	}
}

// codeHash hashes what the verdicts of the mutants depend on. A package that
// cannot be hashed is left to the commit and the mutants to tell apart.
func (e *Engine) codeHash(opts *RunOptions, scope, root string, mutants []mutation.Mutant) string {
	dirs := make(dirSet)
	for _, m := range mutants {
		dirs.add(m.FilePath)
	}

	sorted := dirs.sorted()
	lines := make([]string, 0, len(sorted))

	for _, dir := range sorted {
		hash := "unknown"

		hasher, err := e.inputHasher(opts, scope)
		if err == nil {
			var inputs *analysis.PackageInputs
			if inputs, err = hasher.Inputs(dir); err == nil {
				hash = inputs.Whole
			}
		}

		lines = append(lines, results.Relative(root, dir)+"\x00"+hash)
	}

	// The tests of the importers judge the mutants too.
	for _, importers := range e.importersOf(opts, scope, root, mutants) {
		for _, p := range importers {
			lines = append(lines, p.importPath+"\x00"+p.hash)
		}
	}

	// One package may import several of the mutated ones.
	slices.Sort(lines)

	return shard.HashLines(slices.Compact(lines))
}

// concludePart ends the run of one part: it writes the report that Merge reads,
// and leaves to it what only the whole run can say, the threshold and the pull
// request comment among that. failures are the packages whose tests do not
// pass.
func (e *Engine) concludePart(summary *report.Summary, part *report.Part, failures []execution.PackageFailure, opts *RunOptions, root string) error {
	for _, f := range failures {
		part.FailedDirs = append(part.FailedDirs, results.Relative(root, f.Dir))
	}

	switch {
	case opts.ChangedLines && part.Mutants == 0:
		part.Nothing = e.nothingSelected

		fmt.Println(e.nothingSelected)
	case len(summary.Results) == 0:
		fmt.Printf("Part %d of %d has no mutant to run\n", opts.ShardIndex, opts.ShardCount)
	case opts.Output != formatJSON:
		if err := e.reporter.Generate(summary); err != nil {
			return fmt.Errorf("failed to generate report: %w", err)
		}
	}

	if err := writePartReport(summary, part, root); err != nil {
		return err
	}

	writePackageFailures(os.Stdout, summary.PackageFailures)
	e.timing.Write(os.Stdout, opts.Workers)
	fmt.Println(partLine(opts))

	if opts.Output == "" || opts.Output == formatConsole {
		wd, _ := os.Getwd()
		writeNextSteps(os.Stdout, summary.Results, nextSteps{
			dir:      wd,
			suffix:   moduleSuffix(root),
			testArgs: opts.TestArgs,
			noStore:  e.store == nil,
		})
	}

	return packagesError(summary.PackageFailures)
}

// noFilesPart is concludePart for a run that has no file to mutate, of which
// there are analyzed.
func (e *Engine) noFilesPart(opts *RunOptions, root string, analyzed int) error {
	message := noFilesMessage(opts)
	if opts.ChangedLines {
		message = e.nothingSelected
	}

	e.progress.close()
	fmt.Println(message)

	part := e.describeRun(opts, root, root, nil)
	part.Nothing = message

	if err := writePartReport(&report.Summary{TotalFiles: analyzed}, part, root); err != nil {
		return err
	}

	fmt.Println(partLine(opts))

	return nil
}

// partLine says what a part does not do.
func partLine(opts *RunOptions) string {
	return fmt.Sprintf("Part %d of %d: the threshold and the pull request comment are left to \"gomu merge\", which needs %s of every part",
		opts.ShardIndex, opts.ShardCount, shard.ReportName)
}

// writePartReport writes the report that Merge reads, whatever the format of
// the run. Its file names are relative to the module root, since the parts may
// be merged where the module is checked out elsewhere.
func writePartReport(summary *report.Summary, part *report.Part, root string) error {
	portable := *summary
	portable.Part = part
	portable.Results = slices.Clone(summary.Results)

	for i, r := range portable.Results {
		portable.Results[i].Mutant.FilePath = results.Relative(root, r.Mutant.FilePath)
	}

	generator, err := report.New(formatJSON)
	if err != nil {
		return fmt.Errorf("failed to create reporter: %w", err)
	}

	if err := generator.Generate(&portable); err != nil {
		return fmt.Errorf("failed to write the report of the part: %w", err)
	}

	return nil
}

// rebase makes the file names of a merged report absolute under root, as those
// of a run there are.
func rebase(summary *report.Summary, root string) {
	for i, r := range summary.Results {
		if path := r.Mutant.FilePath; !filepath.IsAbs(path) {
			summary.Results[i].Mutant.FilePath = filepath.Join(root, filepath.FromSlash(path))
		}
	}
}
