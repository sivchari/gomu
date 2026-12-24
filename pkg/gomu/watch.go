package gomu

import (
	"cmp"
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/watch"
)

const (
	// watchPoll is how often Watch looks for saved files, and watchSettle how
	// long they have to stay the same before a pass starts, so that the writes
	// of an editor or a formatter become one. Both are what a save waits before
	// anything happens. A write that comes later, such as that of a formatter
	// run after the save, cancels the pass and starts it again, and a tree that
	// takes long to scan is scanned less often (see watch.Loop).
	watchPoll   = 100 * time.Millisecond
	watchSettle = 50 * time.Millisecond

	// The most lines a report of Watch shows of the survivors, of an error and
	// of the output of tests that do not pass.
	maxWatchSurvivors = 20
	maxWatchErrors    = 5
	maxWatchExcerpt   = 6
)

// Watch runs a changed-lines pass over what patterns name, and another each
// time a file of the module is saved, until ctx ends, which is not an error.
// After each pass it writes one report to w: the counts, the mutants the tests
// did not catch and what changed since the pass before.
//
// The lines are counted from BaseSHA, or else from where HEAD left the base
// branch, up to the files on disk. Verdicts are reused from and stored with the
// results of the module, as in any run. opts.ChangedLines, Incremental, Fresh,
// Only, DryRun, CIMode, Output and the shard fields are ignored.
func Watch(ctx context.Context, w io.Writer, patterns []string, opts *RunOptions) error {
	return watchWith(ctx, w, patterns, opts, watch.Loop{After: time.After, Poll: watchPoll, Settle: watchSettle})
}

// watcher is what Watch keeps from one pass to the next.
type watcher struct {
	w        io.Writer
	patterns []string
	opts     RunOptions
	root     string
	// uncaught says, of each mutant of the last pass that got a verdict,
	// whether the tests did not catch it; nil before the first such pass.
	uncaught map[string]bool
	// broken are the Go files that did not parse.
	broken []string
	// said are the warnings written so far.
	said map[string]bool
}

// warnings returns where the warnings of a pass go: each one is written to w
// once, so that it does not come back with every save, and none of a pass that
// was cancelled, which says nothing about the code.
func (wt *watcher) warnings(ctx context.Context, w io.Writer) io.Writer {
	return writerFunc(func(b []byte) (int, error) {
		select {
		case <-ctx.Done():
			return len(b), nil
		default:
		}

		if wt.said[string(b)] {
			return len(b), nil
		}

		if wt.said == nil {
			wt.said = make(map[string]bool)
		}

		wt.said[string(b)] = true

		n, err := w.Write(b)
		if err != nil {
			return n, fmt.Errorf("failed to write a warning: %w", err)
		}

		return n, nil
	})
}

func watchWith(ctx context.Context, w io.Writer, patterns []string, opts *RunOptions, loop watch.Loop) error {
	wt := &watcher{w: w, patterns: patterns, opts: *(&Engine{}).setDefaultOptions(opts)}
	wt.opts.ChangedLines, wt.opts.Incremental, wt.opts.onDisk = true, true, true
	wt.opts.Fresh, wt.opts.DryRun, wt.opts.CIMode, wt.opts.Only = false, false, false, nil
	wt.opts.Output, wt.opts.Verbose = "", false
	wt.opts.ShardIndex, wt.opts.ShardCount = 0, 0

	// A line that is rewritten needs a terminal; anything else would get a line
	// for every pass.
	if !isTerminal(wt.opts.Progress) {
		wt.opts.Progress = nil
	}

	if err := wt.check(); err != nil {
		return err
	}

	fmt.Fprintf(w, "gomu: watching %s, Ctrl-C stops\n", wt.root)

	loop.Source, loop.Pass = watch.NewScanner(wt.root), wt.pass
	loop.Run(ctx)

	return nil
}

// check fails for what no save can put right: options that make no sense, a
// pattern that names nothing, or no base to count changed lines from.
func (wt *watcher) check() error {
	if err := validateRun(&wt.opts); err != nil {
		return err
	}

	e := &Engine{}

	path, err := e.resolveTarget(wt.patterns, &wt.opts)
	if err != nil {
		return err
	}

	wt.root = moduleRoot(path)

	git := analysis.NewGitIntegration(scopeDir(path))
	git.SetScope(e.scope)

	if _, err := git.GetChangedLines(wt.opts.BaseBranch, wt.opts.BaseSHA, true); err != nil {
		return fmt.Errorf("discover changed lines: %w", err)
	}

	return nil
}

// passResult is what one pass found.
type passResult struct {
	base string // what the lines were compared with
	// files is the number of files with changed lines.
	files    int
	results  []mutation.Result
	failures []report.PackageFailure
}

// pass runs one pass and writes its report, unless ctx ends first. changed are
// the files saved since the last one, and add is that of watch.Loop.Pass.
func (wt *watcher) pass(ctx context.Context, changed []string, add func([]string)) {
	start := time.Now()

	if problems := wt.parse(changed); len(problems) > 0 {
		wt.report("does not compile:", problems)

		return
	}

	found, err := wt.mutate(ctx, add)

	switch {
	case ctx.Err() != nil:
	case err != nil:
		lines := strings.Split(strings.ReplaceAll(err.Error(), wt.root+string(filepath.Separator), ""), "\n")
		wt.report("cannot run:", lines[:min(len(lines), maxWatchErrors)])
	default:
		wt.summarize(start, found)
	}
}

// parse returns the syntax errors of the changed Go files and of those that did
// not parse before. The go command leaves a file whose imports it cannot read
// out of the build, so that without this a pass would not see it.
func (wt *watcher) parse(changed []string) []string {
	var problems, broken []string

	names := slices.Concat(wt.broken, changed)
	slices.Sort(names)

	for _, name := range slices.Compact(names) {
		if !strings.HasSuffix(name, ".go") || slices.Contains(strings.Split(name, "/"), "testdata") {
			continue
		}

		src, err := os.ReadFile(filepath.Join(wt.root, filepath.FromSlash(name)))
		if err != nil {
			continue // removed
		}

		if _, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution); err != nil {
			broken = append(broken, name)

			if len(problems) < maxWatchErrors {
				problems = append(problems, err.Error())
			}
		}
	}

	wt.broken = broken

	return problems
}

// mutate runs the mutants of the changed lines as a changed-lines run does, and
// reports nothing.
func (wt *watcher) mutate(ctx context.Context, add func([]string)) (passResult, error) {
	var found passResult

	// Every pass needs an engine of its own, which loads the packages as they
	// are now.
	opts := wt.opts

	e, err := NewEngine(&opts)
	if err != nil {
		return found, fmt.Errorf("failed to create engine: %w", err)
	}

	defer func() { _ = e.cleanupAndSave(&opts) }()

	e.out, e.onEmbedded = io.Discard, add

	path, err := e.resolveTarget(wt.patterns, &opts)
	if err != nil {
		return found, err
	}

	ignored, err := e.loadIgnoreFile(path, &opts)
	if err != nil {
		return found, err
	}

	e.mutator.SetRoot(wt.root)

	e.progress = startProgress(opts.Progress, false)
	defer e.progress.close()

	e.progress.setPhase("loading packages")

	warn := wt.warnings(ctx, os.Stderr)
	if e.progress != nil && e.progress.live {
		warn = e.progress.writer(warn)
	}

	e.executor.SetWarnWriter(warn)

	_, files, ranges, err := e.discover(path, &opts, ignored)
	if err != nil {
		return found, err
	}

	found.base, found.files = e.comparedBase, len(files)

	if len(files) == 0 {
		return found, nil
	}

	e.openStore(wt.root)

	out, err := e.processFiles(ctx, files, &opts, scopeDir(path), wt.root, ranges)
	if err != nil {
		return found, err
	}

	found.results = out.results
	found.failures = packageFailures(e.executor.Failures(), opts.Timeout)

	return found, nil
}

// report writes one report: the time, a headline and the lines below it.
func (wt *watcher) report(headline string, lines []string) {
	var b strings.Builder

	fmt.Fprintf(&b, "%s  %s\n", time.Now().Format(time.TimeOnly), headline)

	for _, line := range lines {
		fmt.Fprintf(&b, "  %s\n", line)
	}

	_, _ = io.WriteString(wt.w, b.String())
}

// tally is the verdicts of one pass by kind.
type tally struct {
	killed, survived, notCovered, notViable, errors int
	// survivors are the mutants the tests did not catch, and nowKilled those
	// they did not catch in the last pass and do now.
	survivors, nowKilled []mutation.Result
	// failed is the reason of the first error.
	failed string
	// uncaught is watcher.uncaught for the next pass.
	uncaught map[string]bool
}

func (wt *watcher) tally(decided []mutation.Result) tally {
	t := tally{uncaught: make(map[string]bool, len(decided))}

	for _, r := range decided {
		id := r.Mutant.ID
		before, known := wt.uncaught[id]

		switch r.Status {
		case mutation.StatusKilled, mutation.StatusTimedOut:
			t.killed++

			if before {
				t.nowKilled = append(t.nowKilled, r)
			}
		case mutation.StatusSurvived:
			t.survived++
			t.survivors = append(t.survivors, r)
		case mutation.StatusNotCovered:
			t.notCovered++
			t.survivors = append(t.survivors, r)
		case mutation.StatusNotViable:
			t.notViable++
		case mutation.StatusError:
			t.errors++
			t.failed = cmp.Or(t.failed, r.Error)

			// Nothing was decided: what is known from before stands.
			if known {
				t.uncaught[id] = before
			}

			continue
		}

		t.uncaught[id] = r.Status == mutation.StatusSurvived || r.Status == mutation.StatusNotCovered
	}

	return t
}

// summarize writes the report of a pass that ran.
func (wt *watcher) summarize(start time.Time, found passResult) {
	var b strings.Builder

	at := time.Now().Format(time.TimeOnly)
	t := wt.tally(found.results)

	for _, f := range found.failures {
		fmt.Fprintf(&b, "%s  %s: %s\n", at, f.Package, f.Reason)

		lines := strings.Split(f.Output, "\n")
		for _, line := range lines[:min(len(lines), maxWatchExcerpt)] {
			if line != "" {
				fmt.Fprintf(&b, "    %s\n", line)
			}
		}
	}

	judged := len(found.results) - t.errors

	switch {
	case found.files == 0:
		fmt.Fprintf(&b, "%s  nothing to mutate: no lines changed since %s\n", at, found.base)
	case len(found.results) == 0 && len(found.failures) == 0:
		fmt.Fprintf(&b, "%s  nothing to mutate: the lines changed since %s hold no mutants\n", at, found.base)
	// A pass that decided nothing says only why.
	case judged > 0 || len(found.failures) == 0:
		fmt.Fprintf(&b, "%s  %s on lines changed since %s: %s (%.1fs)\n",
			at, mutants(len(found.results)), found.base, t.counts(), time.Since(start).Seconds())
	}

	if t.errors > 0 && len(found.failures) == 0 {
		reason, _, _ := strings.Cut(t.failed, "\n")
		fmt.Fprintf(&b, "  error: %s\n", reason)
	}

	wt.writeMutants(&b, t)
	wt.uncaught = t.uncaught

	_, _ = io.WriteString(wt.w, b.String())
}

// counts lists the verdicts that there are.
func (t tally) counts() string {
	var parts []string

	for _, c := range []struct {
		n    int
		what string
	}{
		{t.killed, "killed"},
		{t.survived, "survived"},
		{t.notCovered, "not covered"},
		{t.notViable, "not viable"},
		{t.errors, "errors"},
	} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.what))
		}
	}

	return strings.Join(parts, ", ")
}

// writeMutants writes the survivors, those new since the last pass first, and
// then what that pass did not catch and this one did.
func (wt *watcher) writeMutants(b *strings.Builder, t tally) {
	isNew := func(r mutation.Result) bool { return wt.uncaught != nil && !wt.uncaught[r.Mutant.ID] }
	sources := make(map[string][]byte)

	line := func(label string, r mutation.Result, mark string) {
		m := r.Mutant

		src, ok := sources[m.FilePath]
		if !ok {
			src, _ = os.ReadFile(m.FilePath)
			sources[m.FilePath] = src
		}

		change := strings.TrimSuffix(hintFor(src, m, m.Function).change, ".")
		fmt.Fprintf(b, "  %-12s %s:%d  %s%s\n", label, results.Relative(wt.root, m.FilePath), m.Line, change, mark)
	}

	order := func(x, y mutation.Result) int {
		return cmp.Or(
			strings.Compare(x.Mutant.FilePath, y.Mutant.FilePath),
			cmp.Compare(x.Mutant.Line, y.Mutant.Line),
			cmp.Compare(x.Mutant.Column, y.Mutant.Column),
		)
	}

	slices.SortStableFunc(t.survivors, func(x, y mutation.Result) int {
		switch {
		case isNew(x) == isNew(y):
			return order(x, y)
		case isNew(x):
			return -1
		}

		return 1
	})
	slices.SortStableFunc(t.nowKilled, order)

	for i, r := range t.survivors {
		if i == maxWatchSurvivors {
			fmt.Fprintf(b, "  and %d more; `gomu survivors` lists them\n", len(t.survivors)-i)

			break
		}

		label, mark := "survived", ""
		if r.Status == mutation.StatusNotCovered {
			label = "not covered"
		}

		if isNew(r) {
			mark = "  [new]"
		}

		line(label, r, mark)
	}

	for _, r := range t.nowKilled {
		line("now killed", r, "")
	}
}
