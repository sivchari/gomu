package gomu

import (
	"fmt"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// packageRun is the mutants of one package directory in a run, and what it
// takes to store their results once the package is done.
type packageRun struct {
	dir string
	// inputs are what the verdicts of the package depend on, or nil when they
	// cannot be hashed, in which case nothing is reused or stored for it.
	inputs *analysis.PackageInputs
	// files are the files of the package that have mutants, relative to the
	// module root.
	files []string
	// members are the indexes of the package's mutants in the run.
	members []int
	// pending is how many of them still have to be run.
	pending int
	// needsTests is set when a verdict taken over says that no test failed or
	// finished, which holds only while the tests of the package pass.
	needsTests bool
	// killerTime is how long the runs that killed those that run again took
	// last time.
	killerTime time.Duration
}

// reusePlan says, for the mutants of a run, which verdicts are taken over from
// the last run and which mutants have to run.
type reusePlan struct {
	mutants []mutation.Mutant
	// results holds one result per mutant: reused ones are final, the others
	// are filled in as they are decided.
	results []mutation.Result
	// toRun are the indexes of the mutants that have to run.
	toRun []int
	// kept holds, for each reused mutant, the entry its verdict was taken from.
	kept map[int]results.Entry
	// killers maps the ID of a mutant that has to run to the test that killed
	// it in the last run.
	killers  map[string]string
	packages []*packageRun
	pkgOf    []*packageRun
	reused   int
	// partial is set when the run decides only some mutants of its files, so
	// that storing its results must not drop the entries of the others.
	partial bool
	// sharded is set for the run of one part, which is partial.
	sharded bool
	// allMutants is the mutant set the run generates.
	allMutants bool
}

// optionsKey describes the options of a run that can change a verdict, for the
// hash of a package's inputs.
func optionsKey(opts *RunOptions) string {
	mode := opts.Engine
	if mode == "" {
		mode = "schemata"
	}

	return strings.Join([]string{
		"gomu=" + results.ToolVersion(),
		"engine=" + mode,
		"select-tests=" + strconv.FormatBool(!opts.NoTestSelection),
		"all-mutants=" + strconv.FormatBool(opts.AllMutants),
		"timeout=" + strconv.Itoa(opts.Timeout),
		"args=" + strings.Join(opts.TestArgs, "\x00"),
	}, "\n")
}

// planReuse decides for every mutant whether the last run's verdict is taken
// over. That is so when the store has a verdict for the mutant's ID that is one
// that says something (never an ERROR) and that was reached from what is still
// as it was: see reusable. Every other mutant runs, the one that was killed
// before with a hint at which test to try first.
//
// scope is the directory the go command lists packages under and root the
// module root that file names in the store are relative to.
func (e *Engine) planReuse(mutants []mutation.Mutant, opts *RunOptions, scope, root string) *reusePlan {
	plan := &reusePlan{
		mutants: mutants,
		results: make([]mutation.Result, len(mutants)),
		killers: make(map[string]string),
		kept:    make(map[int]results.Entry),
		pkgOf:   make([]*packageRun, len(mutants)),
		partial: len(opts.Only) > 0 || opts.ChangedLines || opts.sharded(),
		sharded: opts.sharded(),

		allMutants: opts.AllMutants,
	}

	// Saved with the first package: it says which set survivors and run --only
	// regenerate. A changed-lines run can only widen it, so that the results it
	// adds are found. The parts of a run cover whole files between them.
	wholeFiles := len(opts.Only) == 0 && !opts.ChangedLines
	if e.store != nil && (wholeFiles || (opts.ChangedLines && opts.AllMutants)) {
		e.store.SetAllMutants(opts.AllMutants)
	}

	byDir := make(map[string]*packageRun)

	for i, m := range mutants {
		dir := filepath.Dir(m.FilePath)

		p := byDir[dir]
		if p == nil {
			p = &packageRun{dir: dir}
			byDir[dir] = p

			plan.packages = append(plan.packages, p)
		}

		if rel := results.Relative(root, m.FilePath); !slices.Contains(p.files, rel) {
			p.files = append(p.files, rel)
		}

		p.members = append(p.members, i)
		plan.pkgOf[i] = p
	}

	e.hashPackages(plan.packages, opts, scope)

	for i, m := range mutants {
		p := plan.pkgOf[i]

		entry, found := results.Entry{}, false
		// A run of named mutants is asked to run them.
		if e.store != nil && !opts.Fresh && len(opts.Only) == 0 {
			entry, found = e.store.Lookup(m.ID)
		}

		if found && p.inputs != nil && reusable(entry, p.inputs) {
			plan.results[i] = entry.Result(m)
			plan.kept[i] = entry
			plan.reused++

			if entry.Status != mutation.StatusKilled && entry.Status != mutation.StatusNotViable {
				p.needsTests = true
			}

			continue
		}

		if found && entry.Status == mutation.StatusKilled && entry.KilledBy != "" {
			plan.killers[m.ID] = entry.KilledBy
			p.killerTime += time.Duration(entry.DurationMs) * time.Millisecond
		}

		plan.results[i] = mutation.Result{Mutant: m, Status: mutation.StatusError, Error: "not executed"}
		plan.toRun = append(plan.toRun, i)
		p.pending++
	}

	return plan
}

// maxKillerTime is the most the runs that killed the mutants of a package may
// have taken for their killers to be tried alone before its tests: they are
// tried one at a time, which does not pay off for slow ones.
const maxKillerTime = 5 * time.Second

// baselineOptional returns the directories of the packages whose tests need not
// run as a whole if the stored killers still kill every mutant that runs again
// (see execution.Engine.SetBaselineOptional).
func (plan *reusePlan) baselineOptional() []string {
	var dirs []string

	for _, p := range plan.packages {
		if p.pending > 0 && !p.needsTests && p.killerTime <= maxKillerTime {
			dirs = append(dirs, absDir(p.dir))
		}
	}

	return dirs
}

// absDir returns dir as an absolute path, or as it is if that cannot be told.
func absDir(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}

	return abs
}

// reusable reports whether the verdict stored in entry still holds for a
// package whose inputs are now in.
//
// An entry that follows functions holds while the package's global inputs and
// every function it depends on are as they were. That is every function the
// tests that judged the mutant entered, and the function that holds it; a
// verdict that no test failed on, because the mutant survived or no test
// reached it, also needs the tests unchanged, since one that is added or edited
// might fail. An entry of the whole package holds while nothing in it changed.
func reusable(entry results.Entry, in *analysis.PackageInputs) bool {
	if !results.Reusable(entry.Status) {
		return false
	}

	if entry.Scope != results.ScopeFunction {
		return entry.InputHash == in.Whole
	}

	if entry.InputHash != in.Global {
		return false
	}

	for name, hash := range entry.Functions {
		if now, ok := in.Funcs[name]; !ok || now != hash {
			return false
		}
	}

	switch entry.Status {
	case mutation.StatusSurvived, mutation.StatusNotCovered:
		return entry.Tests == in.Tests
	case mutation.StatusKilled, mutation.StatusTimedOut, mutation.StatusNotViable, mutation.StatusError:
	}

	return true
}

// newEntry returns the entry that stores r, the verdict of a mutant of a package
// whose inputs are in.
//
// A verdict that is known to depend on a set of functions is stored as one that
// follows them. A mutant that does not compile depends on the function that
// holds it and on the package's declarations, and on no test.
func newEntry(root string, r mutation.Result, in *analysis.PackageInputs) results.Entry {
	entry := results.NewEntry(root, r)

	functions := r.Functions
	if r.Status == mutation.StatusNotViable {
		functions = []string{}
		if _, ok := in.Funcs[r.Mutant.Function]; ok {
			functions = []string{r.Mutant.Function}
		}
	}

	deps := make(map[string]string, len(functions))

	for _, name := range functions {
		hash, ok := in.Funcs[name]
		if !ok {
			functions = nil

			break
		}

		deps[name] = hash
	}

	if functions == nil {
		entry.InputHash = in.Whole

		return entry
	}

	entry.Scope = results.ScopeFunction
	entry.InputHash = in.Global
	entry.Tests = in.Tests

	if len(deps) > 0 {
		entry.Functions = deps
	}

	return entry
}

// inputList is what the packages of a run are built from, listed while the run
// goes on. hasher and err are set once done is closed.
type inputList struct {
	done   chan struct{}
	hasher *analysis.InputHasher
	err    error
}

// listInputs starts listing what the packages under scope are built from, which
// takes about as long as generating mutants does.
func (e *Engine) listInputs(opts *RunOptions, scope string) *inputList {
	// The goroutine sees the options as they are now: the run goes on to
	// change some of them.
	flags := buildflags.Discovery(opts.TestArgs)
	env := buildflags.GoEnv(opts.comparesWorkingTree())
	key := optionsKey(opts)
	list := &inputList{done: make(chan struct{})}

	go func() {
		defer close(list.done)
		defer e.timing.Start("list inputs")()

		list.hasher, list.err = analysis.NewInputHasher(scope, flags, env, key)
	}()

	return list
}

// awaitInputs waits for a list that nothing asked for, so that no go command of
// a run outlives it.
func (e *Engine) awaitInputs() {
	if e.inputs != nil {
		<-e.inputs.done
		e.inputs = nil
	}
}

// hashPackages computes the inputs of each package. A package whose inputs
// cannot be hashed keeps none.
func (e *Engine) hashPackages(packages []*packageRun, opts *RunOptions, scope string) {
	hasher, err := e.inputHasher(opts, scope)
	if err != nil {
		log.Printf("Warning: results are neither reused nor stored: %v", err)

		return
	}

	// Before Inputs reads them: a save from here on may not be in the verdicts.
	if e.onEmbedded != nil {
		e.onEmbedded(hasher.EmbeddedFiles())
	}

	for _, p := range packages {
		inputs, err := hasher.Inputs(p.dir)
		if err != nil {
			if opts.Verbose {
				log.Printf("Warning: results of %s are neither reused nor stored: %v", p.dir, err)
			}

			continue
		}

		p.inputs = inputs
	}
}

// inputHasher returns the hasher of the current run, which lists the packages
// under scope once: it takes the listing the run started, or starts one.
func (e *Engine) inputHasher(opts *RunOptions, scope string) (*analysis.InputHasher, error) {
	if e.hasher != nil {
		return e.hasher, nil
	}

	if e.inputs == nil {
		e.inputs = e.listInputs(opts, scope)
	}

	list := e.inputs
	<-list.done

	e.inputs = nil

	if list.err != nil {
		return nil, fmt.Errorf("failed to hash the inputs: %w", list.err)
	}

	e.hasher = list.hasher

	return e.hasher, nil
}

// storable reports whether a later run may take r over. A survivor judged
// without a test that could not be trusted may not be one another time.
func storable(r mutation.Result) bool {
	return results.Reusable(r.Status) && len(r.LeftOut) == 0
}

// packageEntries returns the entries that store the verdicts of the mutants of
// p, which have all been decided. A verdict taken over from the store is kept
// as it was, with the position of its mutant as it is now.
func (plan *reusePlan) packageEntries(p *packageRun, root string) []results.Entry {
	entries := make([]results.Entry, 0, len(p.members))

	for _, i := range p.members {
		if kept, ok := plan.kept[i]; ok {
			entries = append(entries, kept.Refreshed(root, plan.mutants[i]))

			continue
		}

		if r := plan.results[i]; storable(r) {
			entry := newEntry(root, r, p.inputs)
			entry.MinimalSet = !plan.allMutants
			entries = append(entries, entry)
		}
	}

	return entries
}

// storePackage records the results of p, whose mutants have all been decided,
// and writes the store to disk, so that a run interrupted later still keeps
// them.
func (e *Engine) storePackage(p *packageRun, plan *reusePlan, root string, verbose bool) {
	if e.store == nil || p.inputs == nil {
		return
	}

	e.putPackage(p, plan, root)
	e.notePassed(p, root)
	e.saveStore(verbose)
}

// leaveOutKnown has the tests that an earlier run could not trust left out of
// the check of the packages of plan that have no mutant to run, while their
// inputs are what they were then: the one run of that check cannot tell again
// that they fail only sometimes.
func (e *Engine) leaveOutKnown(plan *reusePlan, root string) {
	if e.store == nil {
		return
	}

	for _, p := range plan.packages {
		if p.inputs == nil || p.pending > 0 {
			continue
		}

		if passed := e.store.Passed(results.Relative(root, p.dir)); passed.Inputs == p.inputs.Whole {
			e.executor.LeaveOutKnown(p.dir, passed.Unreliable)
		}
	}
}

// assumePassed spares the run the tests of the packages of plan that passed
// before with the inputs they have now, and with what they read then as it is
// now, and says how many of those with no mutant to run it spared.
func (e *Engine) assumePassed(plan *reusePlan, opts *RunOptions, root string) {
	// With -count or -shuffle "go test" runs tests whose result it has, too.
	if e.store == nil || opts.Fresh || len(opts.Only) > 0 ||
		buildflags.HasTestFlag(opts.TestArgs, "count") || buildflags.HasTestFlag(opts.TestArgs, "shuffle") {
		return
	}

	spared := 0

	for _, p := range plan.packages {
		if p.inputs == nil {
			continue
		}

		passed := e.store.Passed(results.Relative(root, p.dir))
		if passed.Inputs != p.inputs.Whole || !passed.Reads.Unchanged(root) {
			continue
		}

		e.executor.MarkPassed(p.dir)

		if p.pending == 0 {
			spared++
		}
	}

	if spared > 0 {
		e.progress.print(func() {
			fmt.Fprintf(e.stdout(), "Did not rerun the tests of %d package(s), unchanged since they passed\n", spared)
		})
	}
}

// notePassed records in the store what the run knows of the tests of p: what
// they passed with, or which of them are unreliable, or nothing where they fail
// or passed only with other inputs. It reports whether that changed the store.
func (e *Engine) notePassed(p *packageRun, root string) bool {
	if e.store == nil {
		return false
	}

	pkg := results.Relative(root, p.dir)
	before, now := e.store.Passed(pkg), results.Passed{}

	switch unreliable := e.executor.UnreliableExcerpts(p.dir); {
	case p.inputs == nil:
	case len(unreliable) > 0:
		// Kept where the tests fail too: it says what to leave out, and
		// never that they need not run.
		now = results.Passed{Inputs: p.inputs.Whole, Unreliable: unreliable}
	case e.executor.Failure(p.dir) == nil:
		if reads, ran := e.executor.Reads(p.dir); ran {
			now = results.Passed{Inputs: p.inputs.Whole, Reads: reads}
		} else if before.Inputs == p.inputs.Whole {
			// Trusted, or not run here: what was recorded still says when.
			return false
		}
	}

	// The hash of the reads covers which they are.
	if now.Inputs == before.Inputs && now.Reads.Hash == before.Reads.Hash && maps.Equal(now.Unreliable, before.Unreliable) {
		return false
	}

	e.store.SetPassed(pkg, now)

	return true
}

// recordPassed is notePassed for every package of plan, saving what changed.
func (e *Engine) recordPassed(plan *reusePlan, root string, verbose bool) {
	changed := false

	for _, p := range plan.packages {
		changed = e.notePassed(p, root) || changed
	}

	if changed {
		e.saveStore(verbose)
	}
}

// putPackage puts the entries of p in the store: in place of what it has for
// the package's files, or, where the run decides only some of their mutants,
// beside it.
func (e *Engine) putPackage(p *packageRun, plan *reusePlan, root string) {
	if plan.partial {
		e.store.Put(plan.packageEntries(p, root))

		return
	}

	e.store.Replace(p.files, plan.packageEntries(p, root))
}

// storeVerdict writes the verdict of one mutant of p to disk, so that it is
// kept although the run may not get to the end of the package.
func (e *Engine) storeVerdict(p *packageRun, plan *reusePlan, r mutation.Result, root string, verbose bool) {
	if e.store == nil || p.inputs == nil || !storable(r) || e.failedOf(r.Mutant.FilePath) {
		return
	}

	entry := newEntry(root, r, p.inputs)
	entry.MinimalSet = !plan.allMutants

	if err := e.store.Append(entry); err != nil {
		if verbose {
			log.Printf("Warning: failed to save the result: %v", err)
		}

		return
	}

	e.stored++

	if e.afterVerdict != nil {
		e.afterVerdict(r)
	}
}

// refreshReused records the packages whose mutants were all taken over, which no
// run will store: their mutants may have moved within their files.
func (e *Engine) refreshReused(plan *reusePlan, root string, verbose bool) {
	if e.store == nil || (plan.partial && !plan.sharded) {
		return
	}

	refreshed := false

	for _, p := range plan.packages {
		if p.pending == 0 && p.inputs != nil {
			e.putPackage(p, plan, root)

			refreshed = true
		}
	}

	if refreshed {
		e.saveStore(verbose)
	}
}

// saveStore writes the store to disk.
func (e *Engine) saveStore(verbose bool) {
	if err := e.store.Save(); err != nil && verbose {
		log.Printf("Warning: failed to save the results: %v", err)
	}
}

// tracked returns the directories of the packages whose functions are recorded
// when their tests are, with their test files.
func (plan *reusePlan) tracked() map[string][]string {
	out := make(map[string][]string)

	for _, p := range plan.packages {
		if p.inputs == nil {
			continue
		}

		out[absDir(p.dir)] = p.inputs.TestFiles
	}

	return out
}

// groupDigits writes n with a comma between thousands.
func groupDigits(n int) string {
	s := strconv.Itoa(n)

	var b strings.Builder

	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}

		b.WriteRune(c)
	}

	return b.String()
}

// reuseSummary is the line that says how many results were taken over.
func reuseSummary(reused, total int) string {
	return fmt.Sprintf("Reused %s of %s results from the last run; --fresh reruns them", groupDigits(reused), groupDigits(total))
}
