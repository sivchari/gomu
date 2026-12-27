package execution

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/compilecheck"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

// Mode selects how mutants are executed.
type Mode string

const (
	// ModeSchemata builds each package once with all of its mutants switchable
	// at run time, and runs the test binary once per mutant. Mutants that
	// cannot be switched are run in ModeOverlay.
	ModeSchemata Mode = "schemata"
	// ModeOverlay builds a program per mutant with "go test -overlay".
	ModeOverlay Mode = "overlay"
)

// ParseMode converts the name used on the command line to a Mode.
func ParseMode(name string) (Mode, error) {
	switch Mode(name) {
	case ModeSchemata, ModeOverlay:
		return Mode(name), nil
	case "":
		return ModeSchemata, nil
	}

	return "", fmt.Errorf("unknown engine %q (want %q or %q)", name, ModeSchemata, ModeOverlay)
}

// Phase names a stage of a run that starts test binaries.
type Phase int

// The stages of a run, in order.
const (
	// PhaseBaseline is the run of all tests with no mutant on.
	PhaseBaseline Phase = iota
	// PhaseCopy runs them in copies of the module, to see that they do there
	// what they do in their directory.
	PhaseCopy
	// PhaseList lists the tests of a package.
	PhaseList
	// PhaseRecord runs the tests to record which sites they pass.
	PhaseRecord
	// PhaseMutants runs the tests with a mutant on.
	PhaseMutants
	// PhaseAlone runs a test that killed a mutant alone, with no mutant on.
	PhaseAlone
	numPhases
)

func (p Phase) String() string {
	return [...]string{"baseline", "copy", "list", "record", "mutants", "alone"}[p]
}

// PhaseStats is how many test processes a stage started and how long they ran,
// added up over all workers.
type PhaseStats struct {
	Processes int
	Time      time.Duration
}

type phaseCounter struct{ runs, nanos atomic.Int64 }

// runBinary runs a test binary and counts the process in phase.
func (r *run) runBinary(phase Phase, b binaryRun) mutation.Result {
	// Only where a mutant is judged: the runs without one find out how the
	// tests behave, and the recording ones which mutants each of them runs.
	if phase == PhaseMutants || phase == PhaseAlone {
		b.args = r.e.leaveOut(b.dir, "-test.skip=", b.args)
	}

	start := time.Now()
	b.protectGitIndex = r.e.protectGitIndex
	b.temp = &r.e.temp
	b.deadline = r.e.readsDeadline(b.dir)
	res := r.e.inPackage(b.dir, func(dir string) mutation.Result {
		b.dir = dir

		defer r.e.timing.Start(phase.String())()

		return runTestBinary(r.ctx, b)
	})

	r.e.stats.phases[phase].runs.Add(1)
	r.e.stats.phases[phase].nanos.Add(int64(time.Since(start)))

	return res
}

// Stats counts what a run did.
type Stats struct {
	// Packages is the number of packages whose mutants were built together.
	Packages int
	// Builds is the number of test binaries built, one per package.
	Builds int
	// Switched is the number of mutants run from a test binary built once per
	// package; Overlaid is the number built on their own.
	Switched int
	Overlaid int
	// BuildFailures is the number of packages whose rewritten form did not
	// build, whose mutants then ran in overlay mode.
	BuildFailures int
	// BaselineFailures is the number of packages whose tests failed with no
	// mutant on; their mutants are reported as errors.
	BaselineFailures int
	// Verified is the number of mutants run in both modes, and Mismatches the
	// number the two modes disagreed on.
	Verified   int
	Mismatches int
	// Selected is the number of packages whose mutants run only against the
	// tests that run their code, and SelectionFailures the number of packages
	// where that could not be done and every test runs for each mutant.
	Selected          int
	SelectionFailures int
	// KillerFirst is the number of mutants decided by running the test that
	// killed them in an earlier run, alone.
	KillerFirst int
	// QuickFirst is the number of mutants decided by the quick tests that run
	// their code, ahead of the others.
	QuickFirst int
	// RecordedEach is the number of packages whose tests had to be run one by
	// one to record what they pass, because the stack of a single run does not
	// say it.
	RecordedEach int
	// NotCovered is the number of mutants no test runs.
	NotCovered int
	// Unchanged is the number of mutants that survive without a run: their
	// expression had the original's value every time the tests ran it.
	Unchanged int
	// Restored is the number of test processes that left the copy of the
	// module they ran in changed.
	Restored int
	// Phases counts the test processes of each stage.
	Phases [numPhases]PhaseStats
	// Fallbacks lists every mutant that was built on its own although the run
	// is in ModeSchemata, with the reason.
	Fallbacks []Fallback
}

// Fallback is a mutant built on its own in ModeSchemata, and why.
type Fallback struct {
	Mutant mutation.Mutant
	Reason string
}

type statsCounters struct {
	packages, builds, switched, overlaid, buildFailures, baselineFailures, verified, mismatches atomic.Int64
	selected, selectionFailures, notCovered, recordedEach, killerFirst, restored, quickFirst    atomic.Int64
	unchanged                                                                                   atomic.Int64

	phases [numPhases]phaseCounter

	mu        sync.Mutex
	fallbacks []Fallback
}

// fallback records why m is built on its own.
func (c *statsCounters) fallback(m mutation.Mutant, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.fallbacks = append(c.fallbacks, Fallback{Mutant: m, Reason: reason})
}

// Stats returns what the runs so far did.
func (e *Engine) Stats() Stats {
	var phases [numPhases]PhaseStats
	for i := range phases {
		phases[i] = PhaseStats{int(e.stats.phases[i].runs.Load()), time.Duration(e.stats.phases[i].nanos.Load())}
	}

	return Stats{
		Phases:           phases,
		Packages:         int(e.stats.packages.Load()),
		Builds:           int(e.stats.builds.Load()),
		Switched:         int(e.stats.switched.Load()),
		Overlaid:         int(e.stats.overlaid.Load()),
		BuildFailures:    int(e.stats.buildFailures.Load()),
		BaselineFailures: int(e.stats.baselineFailures.Load()),
		Verified:         int(e.stats.verified.Load()),
		Mismatches:       int(e.stats.mismatches.Load()),

		Selected:          int(e.stats.selected.Load()),
		SelectionFailures: int(e.stats.selectionFailures.Load()),
		NotCovered:        int(e.stats.notCovered.Load()),
		Unchanged:         int(e.stats.unchanged.Load()),
		RecordedEach:      int(e.stats.recordedEach.Load()),
		KillerFirst:       int(e.stats.killerFirst.Load()),
		QuickFirst:        int(e.stats.quickFirst.Load()),
		Restored:          int(e.stats.restored.Load()),
		Fallbacks:         e.fallbacks(),
	}
}

// fallbacks returns a copy of the recorded fallbacks, in source order.
func (e *Engine) fallbacks() []Fallback {
	e.stats.mu.Lock()
	defer e.stats.mu.Unlock()

	out := slices.Clone(e.stats.fallbacks)

	slices.SortStableFunc(out, func(a, b Fallback) int {
		return cmp.Or(
			strings.Compare(a.Mutant.FilePath, b.Mutant.FilePath),
			a.Mutant.Line-b.Mutant.Line,
			a.Mutant.Column-b.Mutant.Column,
		)
	})

	return out
}

// SetMode selects how mutants are executed. The default is ModeSchemata.
func (e *Engine) SetMode(m Mode) {
	e.mode = m
}

// SetVerify makes a run execute n of the mutants that ran in a test binary
// built once per package a second time, built on its own, and compare the two
// outcomes. Where they differ a warning is written and the second outcome is
// kept. It has no effect in ModeOverlay.
func (e *Engine) SetVerify(n int) {
	e.verify = n
}

// SetTestSelection chooses whether a mutant is run only against the tests that
// run its code, which are found by running each test alone once per package.
// The default is true. It has no effect in ModeOverlay.
func (e *Engine) SetTestSelection(on bool) {
	e.selectTests = on
}

// SetPriorKillers gives, by mutant ID, the test that killed each mutant in an
// earlier run. A mutant that has to run again runs that test first, alone, and
// when it fails the mutant is killed without running the other tests that
// reach it. It only speeds up a run and never changes a verdict, and has no
// effect where tests are not selected.
func (e *Engine) SetPriorKillers(killers map[string]string) {
	e.priorKillers = killers
}

// SetTracked asks for the functions of the packages in dirs, which are the keys,
// to be recorded when their tests are: each mutant's result then lists the
// functions its verdict depends on (see mutation.Result.Functions). The value is
// the test files of the package, which are rewritten to record too. It only has
// an effect where tests are selected.
func (e *Engine) SetTracked(dirs map[string][]string) {
	e.tracked = make(map[string][]string, len(dirs))

	for dir, tests := range dirs {
		e.tracked[filepath.Clean(dir)] = tests
	}
}

// SetNoteWriter sets where the reasons a package's tests are recorded one by
// one go; the default is to discard them.
func (e *Engine) SetNoteWriter(w io.Writer) {
	e.note = w
}

// noteEach says why the tests of dir are recorded one by one.
func (e *Engine) noteEach(dir, reason string) {
	if e.note == nil {
		return
	}

	e.warnMu.Lock()
	defer e.warnMu.Unlock()

	fmt.Fprintf(e.note, "Note: the tests of %s are recorded one by one: %s\n", dir, reason)
}

// SetWarnWriter sets where warnings go; the default is standard error.
func (e *Engine) SetWarnWriter(w io.Writer) {
	e.warn = w
}

// warnf writes a warning, one at a time.
func (e *Engine) warnf(format string, args ...any) {
	e.warnMu.Lock()
	defer e.warnMu.Unlock()

	fmt.Fprintf(e.warn, format, args...)
}

// RunAll runs the tests of every mutant, workers at a time, and returns the
// results in the order of mutants. timeout, in seconds, is how long the tests of
// a package may take without a mutant, and an upper bound for a run with one,
// whose limit otherwise follows from how long the tests took without (see
// mutantLimit). Mutants of all packages share one queue, so
// the build of one package overlaps with the test runs of another. workers
// bounds the test processes and builds; the compile checks that come before
// them use as many goroutines as there are CPUs (see scheduleSchemata).
//
// onResult, if not nil, is called once per mutant as soon as its result is
// known, possibly from several goroutines at once. When ctx ends, running
// tests are killed with their children and the mutants not yet finished come
// back with StatusError; the context's error is returned.
func (e *Engine) RunAll(ctx context.Context, mutants []mutation.Mutant, workers, timeout int, onResult func(int, mutation.Result)) ([]mutation.Result, error) {
	if len(mutants) == 0 {
		return nil, nil
	}

	// Close removed the directory of an engine that is used again.
	if _, err := os.Stat(e.overlay.baseDir); errors.Is(err, fs.ErrNotExist) {
		if e.overlay, err = NewOverlayMutator(); err != nil {
			return nil, err
		}
	}

	r := &run{
		e:        e,
		ctx:      ctx,
		timeout:  timeout,
		workers:  workers,
		mutants:  mutants,
		results:  make([]mutation.Result, len(mutants)),
		onResult: onResult,
		sched:    newScheduler(),
	}

	r.sched.timing = e.timing

	for i, m := range mutants {
		r.results[i] = mutation.Result{Mutant: m, Status: mutation.StatusError, Error: "not executed"}
	}

	testBinArgs, ok := buildflags.TestBinary(e.testArgs)

	switch {
	case e.mode != ModeSchemata:
		r.scheduleOverlay()
	case !ok:
		r.scheduleOverlayBecause("a test flag cannot be given to a compiled test binary")
	case e.bc == nil || e.checker == nil:
		r.scheduleOverlayBecause("the packages were not type-checked")
	default:
		r.testBinArgs = testBinArgs
		r.ownTimeout = buildflags.HasTestFlag(e.testArgs, "timeout")
		r.selecting = e.selectTests

		if reason := selectionBlocker(e.testArgs); r.selecting && reason != "" {
			r.selecting = false

			e.warnf("Note: every test runs for each mutant: %s\n", reason)
		}

		r.comparing = r.selecting && e.comparesValues(ctx)

		r.scheduleSchemata()
	}

	defer e.removeCopies()

	r.sched.run(workers)
	r.checks.wait()

	if err := ctx.Err(); err != nil {
		return r.results, fmt.Errorf("interrupted: %w", err)
	}

	if e.mode == ModeSchemata && e.verify > 0 {
		r.verifySample(workers)

		if err := ctx.Err(); err != nil {
			return r.results, fmt.Errorf("interrupted: %w", err)
		}
	}

	return r.results, nil
}

// run is the state of one RunAll.
type run struct {
	outdated sync.Once
	e        *Engine
	ctx      context.Context
	timeout  int
	workers  int
	mutants  []mutation.Mutant
	results  []mutation.Result

	onResult func(int, mutation.Result)
	sched    *scheduler
	// checks runs the compile checks, apart from the scheduler's workers.
	checks checkPool

	testBinArgs []string
	ownTimeout  bool
	// selecting is set when the tests a mutant runs against are chosen.
	selecting bool
	// comparing is set when the recording run compares values too (see
	// Engine.comparesValues).
	comparing bool
	nextStage atomic.Int64
	reportMu  sync.Mutex
}

// finish records the result of mutant i.
func (r *run) finish(i int, result mutation.Result) {
	result = r.e.judged(result)
	r.results[i] = result

	if r.onResult != nil {
		r.reportMu.Lock()
		r.onResult(i, result)
		r.reportMu.Unlock()
	}
}

// comparesValues reports whether the values one run of the tests sees say what
// another sees: not with -shuffle, which runs them in another order, and not
// with -race, which would report what only a comparison reads. GOFLAGS gives
// the go command flags as well.
func (e *Engine) comparesValues(ctx context.Context) bool {
	out, err := e.goCommand(ctx, "", []string{"env", "GOFLAGS"}).Output()
	flags := slices.Clone(e.testArgs)

	for _, flag := range strings.Fields(string(out)) {
		flags = append(flags, strings.Trim(flag, `'"`))
	}

	return err == nil && !buildflags.HasTestFlag(flags, "race") && !buildflags.HasTestFlag(flags, "shuffle")
}

// scheduleOverlayBecause is scheduleOverlay for a run that was meant to switch
// its mutants and cannot, for reason.
func (r *run) scheduleOverlayBecause(reason string) {
	for _, m := range r.mutants {
		r.e.stats.fallback(m, reason)
	}

	r.scheduleOverlay()
}

// scheduleOverlay queues, per package, its baseline run and then one go test
// per mutant.
func (r *run) scheduleOverlay() {
	for _, g := range r.groups() {
		r.sched.submitCost(prioBuild, int64(len(g.members)), func() {
			if r.ctx.Err() != nil || !r.goBaseline(g) {
				return
			}

			for _, i := range g.members {
				r.sched.submit(prioRun, func() {
					if r.ctx.Err() != nil {
						return
					}

					r.e.stats.overlaid.Add(1)
					r.finish(i, r.e.runMutation(r.ctx, r.mutants[i], g.goLimit, nil))
				})
			}
		})
	}
}

// pkgRun is the mutants of one package directory.
type pkgRun struct {
	dir     string
	members []int // indexes into run.mutants
	paths   []string
	// verdicts[k] is the compile check of members[k]; done[k] marks a member
	// whose result is already final.
	verdicts []compilecheck.Result
	done     []bool
	// checks counts the members whose compile check is still outstanding.
	checks atomic.Int64
	// outstanding counts the jobs still using the stage directory.
	outstanding atomic.Int64
	stageDir    string
	// baselineFailed is set when the tests of g fail with no mutant on.
	baselineFailed atomic.Bool
	// checking is held to read by each mutant built on its own while it runs,
	// and to write while copies are checked between mutants: how the processes
	// of the package are kept apart is not settled then.
	checking sync.RWMutex
	// goLimit is how long a mutant built on its own may run, from how long
	// "go test" took on the original package. It is zero until that run passed.
	goLimit time.Duration
}

// groups collects the mutants by package directory, in order of appearance.
func (r *run) groups() []*pkgRun {
	byDir := make(map[string]*pkgRun)

	var order []*pkgRun

	for i, m := range r.mutants {
		path, err := filepath.Abs(m.FilePath)
		if err != nil {
			path = m.FilePath
		}

		dir := filepath.Dir(path)

		g := byDir[dir]
		if g == nil {
			g = &pkgRun{dir: dir}
			byDir[dir] = g
			order = append(order, g)
		}

		g.members = append(g.members, i)
		g.paths = append(g.paths, path)
		g.done = append(g.done, false)
	}

	return order
}

// limit returns how long a mutant may run given the baseline's duration. The
// timeout of the run only bounds it from above.
func (r *run) limit(baseline time.Duration) time.Duration {
	return mutantLimit(baseline, time.Duration(r.timeout)*time.Second)
}

// goBaseline runs "go test" on the original package. It returns true when the
// tests pass, and sets the time limit of the package's mutants that are built
// on their own. Otherwise every mutant of g still open is reported as an
// error, since a failure that was there before the mutation kills nothing.
func (r *run) goBaseline(g *pkgRun) bool {
	if g.goLimit > 0 {
		return true
	}

	base := r.runGoBaseline(g)
	r.e.observe(g.dir, base, true)

	took, unreliable := r.e.passedElsewhere(g.dir, base)

	switch {
	case base.Status == mutation.StatusSurvived, unreliable:
		if !unreliable {
			took = time.Duration(base.ExecutionTime) * time.Millisecond
		}

		g.goLimit = r.limit(took)
		r.e.MarkPassed(g.dir)
		r.probeBuilt(g)

		return true
	case r.ctx.Err() != nil:
		return false
	}

	r.failPackage(g, base, string(ModeOverlay))

	return false
}

// probeBuilt is probe for a package whose mutants are built on their own and
// whose baseline was not run from a test binary built once: it builds one.
func (r *run) probeBuilt(g *pkgRun) {
	if r.e.isolationOf(g.dir) != nil {
		return
	}

	args, ok := buildflags.TestBinary(r.e.testArgs)
	if !ok {
		r.e.runInPlace(g.dir, "a test flag cannot be given to a compiled test binary")

		return
	}

	stage, err := os.MkdirTemp(r.e.overlay.baseDir, "copycheck_")
	if err != nil {
		r.e.runInPlace(g.dir, err.Error())

		return
	}

	defer func() { _ = os.RemoveAll(stage) }()

	overlayPath, err := r.e.baselineOverlay(g.dir, g.paths[0])
	if err != nil {
		r.e.runInPlace(g.dir, err.Error())

		return
	}

	bin, output, err := r.e.compileTests(r.ctx, g.dir, overlayPath, stage)

	switch {
	case r.ctx.Err() != nil:
		return
	case err != nil:
		r.e.runInPlace(g.dir, "their test binary cannot be built: "+firstLine(output+err.Error()))

		return
	case bin == "":
		// No test, so no process to keep apart.
		return
	}

	unmutated := binaryRun{
		bin:        bin,
		dir:        g.dir,
		args:       r.e.leaveOut(g.dir, "-test.skip=", append(args, "-test.v")),
		timeout:    time.Duration(r.timeout) * time.Second,
		ownTimeout: buildflags.HasTestFlag(r.e.testArgs, "timeout"),
	}

	var slowest atomic.Int64

	r.probe(g.dir, unmutated, &slowest, func() mutation.Result {
		return r.runBinary(PhaseBaseline, unmutated)
	})

	g.goLimit = max(g.goLimit, r.limit(time.Duration(slowest.Load())*time.Millisecond))
}

// runGoBaseline is the "go test" of goBaseline, with the memory watcher of the
// mutants' runs, which finds the bound their memory gets.
func (r *run) runGoBaseline(g *pkgRun) mutation.Result {
	// -count=1: a cached result says neither how long the tests take nor how
	// much memory they hold.
	args := []string{"test", "-vet=off", "-failfast", "-count=1"}

	overlayPath, err := r.e.baselineOverlay(g.dir, g.paths[0])
	if err != nil {
		return mutation.Result{Status: mutation.StatusError, Error: err.Error()}
	}

	if overlayPath != "" {
		args = append(args, "-overlay="+overlayPath)
	}

	args = append(append(args, r.e.leaveOut(g.dir, "-skip=", r.e.testArgs)...), ".")

	return r.e.measureMemory(g.dir, func(bound int64) mutation.Result {
		// Tests that run one process at a time do so here too.
		if s := r.e.isolationOf(g.dir); s != nil {
			defer s.acquire()()
		}

		defer r.e.timing.Start("go test baseline")()

		return r.e.goTest(r.ctx, g.dir, args, time.Duration(r.timeout)*time.Second, memoryEnv+"="+strconv.FormatInt(bound, 10))
	})
}

// failPackage reports every mutant of g that is still open as an error, because
// the package's tests do not pass on the original code (base is that run).
func (r *run) failPackage(g *pkgRun, base mutation.Result, engine string) {
	r.e.stats.baselineFailures.Add(1)

	if base.Error != errNoTestRan {
		r.e.markFailed(g.dir, base)
	}

	reason := "the tests of the package do not pass without any mutation (" + string(base.Status)
	if base.Error != "" {
		reason += ": " + base.Error
	}

	reason += ")"

	for k, i := range g.members {
		if g.done[k] {
			continue
		}

		g.done[k] = true

		r.finish(i, mutation.Result{
			Mutant:   r.mutants[i],
			Status:   mutation.StatusError,
			Error:    reason,
			Output:   base.Output,
			ExitCode: base.ExitCode,
			Engine:   engine,
		})
	}
}

// scheduleSchemata groups the mutants by package and starts their compile
// checks on r.checks; the rest follows from the jobs that finish.
//
// The checks run on runtime.GOMAXPROCS goroutines whatever the number of
// workers is: workers bound the test processes and builds, whereas a check is
// in-process CPU work that is only limited by the cores. Each package holds
// the scheduler (see scheduler.hold) until its last check has queued its
// build, so the build starts as soon as the package is checked, and run only
// returns when no check or job is left. A cancelled context makes the
// remaining checks return at once. The shared state a check touches is safe
// for concurrent use: compilecheck.Checker, the token.FileSet it adds to and
// removes from, and the overlay's reads of the source.
func (r *run) scheduleSchemata() {
	var tasks []func()

	for _, g := range r.groups() {
		g.verdicts = make([]compilecheck.Result, len(g.members))
		g.checks.Store(int64(len(g.members)))

		// The package's build is queued by its last check, which may come
		// after the scheduler has run out of other jobs.
		r.sched.hold()

		for k := range g.members {
			tasks = append(tasks, func() { r.sched.execute(func() { r.check(g, k) }) })
		}
	}

	r.checks.start(runtime.GOMAXPROCS(0), tasks)
}

// check decides whether member k of g compiles, and queues the package's
// build once every member has been decided.
func (r *run) check(g *pkgRun, k int) {
	defer func() {
		if g.checks.Add(-1) == 0 {
			r.sched.submitCost(prioBuild, int64(len(g.members)), func() { r.build(g) })
			r.sched.release()
		}
	}()

	if r.ctx.Err() != nil {
		g.done[k] = true

		return
	}

	defer r.e.timing.Start("compile check")()

	i := g.members[k]
	m := r.mutants[i]
	base := mutation.Result{Mutant: m, Status: mutation.StatusError}

	path, mutated, err := r.e.overlay.MutatedSource(m)
	if err != nil {
		base.Error = fmt.Sprintf("Failed to prepare mutation: %v", err)
		g.done[k] = true

		r.finish(i, base)

		return
	}

	g.paths[k] = path
	g.verdicts[k] = r.e.checker.Check(path, mutated)

	if g.verdicts[k].Verdict == compilecheck.Fails {
		g.done[k] = true

		r.finish(i, notViable(base, g.verdicts[k].Message))
	}
}

// build rewrites g's package, builds it once, and queues a test run for every
// mutant of it that is still open.
func (r *run) build(g *pkgRun) {
	var viable, other []int // indexes into g.members

	// reasons says why a member of other is not switched.
	reasons := make(map[int]string)

	for k := range g.members {
		switch {
		case g.done[k]:
		case g.verdicts[k].Verdict == compilecheck.Compiles:
			viable = append(viable, k)
		default:
			other = append(other, k)

			reasons[k] = "go/types cannot tell whether it compiles: " + g.verdicts[k].Message
		}
	}

	if r.ctx.Err() != nil {
		return
	}

	r.e.stats.packages.Add(1)

	r.warnOutdated(g, other)

	var copies sync.WaitGroup

	copies.Go(func() { r.warmCopies(g.dir, len(viable)) })

	plan, planErr := r.plan(g, viable)

	copies.Wait()

	if len(other) == 0 && len(viable) > 0 {
		if viable = r.killAlone(g, plan, viable); len(viable) == 0 {
			// Nothing else runs; the tests count as passing from here on.
			r.e.MarkPassed(g.dir)
			_ = os.RemoveAll(g.stageDir)

			return
		}
	}

	// next runs the mutants once the baseline is known. A package whose
	// rewritten form fails its tests while the original passes them has its
	// mutants built one by one.
	var next func(mutation.Result)

	start := func() {
		switch {
		case plan == nil || plan.noTests:
			r.dispatch(g, plan, planErr, viable, other, reasons)
		case r.selecting:
			r.baselineAndRecord(g, plan, next)
		default:
			next(r.baseline(g, plan))
		}
	}

	next = func(base mutation.Result) {
		if base.Status != mutation.StatusSurvived {
			r.e.explainBuild(g.dir, base)
		}

		switch {
		case base.Status == mutation.StatusSurvived:
			r.dispatch(g, plan, planErr, viable, other, reasons)
		case !r.originalPasses(g, base):
			// Every mutant of the package has been reported, and nothing is
			// left to run.
			_ = os.RemoveAll(g.stageDir)
		case len(plan.rewritten.Compared) > 0:
			// The function literals of the comparisons rename those of the
			// program, which a test may check: it is built once more without.
			_ = os.RemoveAll(g.stageDir)
			g.baselineFailed.Store(false)
			plan, planErr = r.plan(g, viable, schemata.WithoutValues())

			start()
		default:
			r.dispatch(g, nil, "the tests do not pass with the mutants switched in", viable, other, reasons)
		}
	}

	start()
}

// warnOutdated says, once a run, that this build of gomu is too old to
// type-check the package of the members of other, and what to do about it.
func (r *run) warnOutdated(g *pkgRun, other []int) {
	if len(other) == 0 {
		return
	}

	pkg, err := r.e.bc.LoadPackage(g.paths[other[0]])
	if err != nil || pkg.OutdatedGo == "" {
		return
	}

	r.outdated.Do(func() {
		r.e.warnf("Warning: gomu was built with %s, too old for the go command, so it builds every mutant on its own; "+
			"rebuild it: go install github.com/sivchari/gomu/cmd/gomu@latest\n", pkg.OutdatedGo)
	})
}

// originalPasses reports whether the tests of g pass on the original code after
// base, the run of its rewritten form, did not. Where they do not, every mutant
// of g still open has been reported as an error.
func (r *run) originalPasses(g *pkgRun, base mutation.Result) bool {
	switch {
	case r.ctx.Err() != nil:
		return false
	case base.Status == mutation.StatusTimedOut, base.Error == errNoTestRan:
		// Running them again would take as long, or select no test again.
		r.failPackage(g, base, string(ModeSchemata))

		return false
	}

	return r.goBaseline(g)
}

// baselineAndRecord runs the baseline of g, which says where its tests can
// run, and records them, and calls next with the baseline once both are done.
// They run at once where that decides what both would one after the other (see
// run.runTrial), and in turn otherwise.
func (r *run) baselineAndRecord(g *pkgRun, plan *builtPlan, next func(mutation.Result)) {
	if base, ok := r.runTrial(g, plan); ok {
		r.afterTrial(g, plan, base, next)

		return
	}

	base := r.baseline(g, plan)
	if base.Status != mutation.StatusSurvived {
		g.baselineFailed.Store(true)
	}

	r.recordThen(g, plan, func(sel *selection) {
		plan.sel = sel

		next(base)
	})
}

// dispatch queues the test runs of the members of g: those switched in plan
// and, in other, those built on their own for the reasons given.
func (r *run) dispatch(g *pkgRun, plan *builtPlan, planErr string, viable, other []int, reasons map[int]string) {
	switch {
	case plan == nil:
		other = append(other, viable...)

		for _, k := range viable {
			reasons[k] = planErr
		}
	case plan.noTests:
		// "go test" has nothing to run in such a package, whichever way its
		// mutants are built.
		r.e.MarkPassed(g.dir)

		for _, k := range viable {
			i := g.members[k]

			r.e.stats.switched.Add(1)
			r.finish(i, r.runSwitched(g, plan, i, 0, 0))
		}
	default:
		for _, k := range viable {
			if _, switched := plan.ids[k]; !switched {
				other = append(other, k)

				reasons[k] = plan.rewritten.Fallback[k]
				if reasons[k] == "" {
					reasons[k] = "the mutant is not in the rewritten package"
				}
			}
		}
	}

	// Mutants built on their own are judged by a go test of their own; its
	// baseline decides how long they get.
	if len(other) > 0 && !r.goBaseline(g) {
		_ = os.RemoveAll(g.stageDir)

		return
	}

	count := len(other)
	if plan != nil && !plan.noTests {
		count += len(plan.ids)
	}

	g.outstanding.Store(int64(count))

	if count == 0 && g.stageDir != "" {
		_ = os.RemoveAll(g.stageDir)
	}

	release := func() {
		if g.outstanding.Add(-1) == 0 && g.stageDir != "" {
			_ = os.RemoveAll(g.stageDir)
		}
	}

	for _, k := range other {
		i := g.members[k]

		// Building one takes longer than all but a mutant that hangs.
		r.sched.submitCost(prioRun, buildCost+g.goLimit.Milliseconds()/10, func() {
			defer release()

			g.checking.RLock()
			defer g.checking.RUnlock()

			if r.ctx.Err() != nil {
				return
			}

			r.e.stats.overlaid.Add(1)
			r.e.stats.fallback(r.mutants[i], reasons[k])

			verdict := g.verdicts[k]
			res := r.e.runMutation(r.ctx, r.mutants[i], g.goLimit, &verdict)

			// Every test of the package judged it, whatever it reaches.
			if plan != nil && plan.sel != nil {
				res.Functions = plan.sel.functionsFor(r.mutants[i].Function, nil, true)
			}

			r.finish(i, res)
		})
	}

	if plan == nil || plan.noTests {
		return
	}

	// One job runs them where only one process may at a time, so that no other
	// worker waits for it.
	if plan.trial != nil {
		r.sched.submit(prioRun, func() { r.runSerially(g, plan, release) })

		return
	}

	for _, m := range r.switched(g, plan) {
		r.submitSwitched(g, plan, m, release)
	}
}

// switched is a mutant that is switched on in the binary of its package.
type switched struct {
	// i is its index in run.mutants, id the GOMU_ACTIVE value of it and key
	// what its site is recorded as.
	i, id, key int
	// cost is how long its run is expected to take, in milliseconds.
	cost int64
}

// switched returns the mutants of g that plan switches, in the order of the
// package's members.
func (r *run) switched(g *pkgRun, plan *builtPlan) []switched {
	out := make([]switched, 0, len(plan.ids))

	for k := range g.members {
		id, ok := plan.ids[k]
		if !ok {
			continue
		}

		i, key := g.members[k], plan.rewritten.Key[k]
		m := switched{i: i, id: id, key: key}

		// One that survives without a run costs nothing.
		if !r.unchanged(plan, i, id) {
			m.cost = expectedCost(plan, key)
		}

		out = append(out, m)
	}

	return out
}

// runOne runs the mutant m of g and calls release.
func (r *run) runOne(g *pkgRun, plan *builtPlan, m switched, release func()) {
	defer release()

	if r.ctx.Err() != nil {
		return
	}

	r.e.stats.switched.Add(1)
	r.finish(m.i, r.runSwitched(g, plan, m.i, m.id, m.key))
}

// submitSwitched queues the run of the mutant m of g.
func (r *run) submitSwitched(g *pkgRun, plan *builtPlan, m switched, release func()) {
	r.sched.submitCost(prioRun, m.cost, func() { r.runOne(g, plan, m, release) })
}

// buildCost is what the build of a mutant on its own is expected to take, in
// milliseconds, before its tests.
const buildCost = 1500

// expectedCost returns how long the tests that pass the site recorded as key
// are expected to take, in milliseconds, or 0 where that is not known.
func expectedCost(plan *builtPlan, key int) int64 {
	if plan.sel == nil || len(plan.sel.passes[key]) == 0 {
		return 0
	}

	return plan.sel.expected(plan.sel.passes[key]).Milliseconds()
}

// builtPlan is a package built once.
type builtPlan struct {
	bin string
	// ids maps a member of the package to the GOMU_ACTIVE value of its mutant.
	ids map[int]int
	// noTests is set when the package has no test to run.
	noTests   bool
	rewritten *schemata.Plan
	// sel says which tests run the code of each mutant; nil runs all of them
	// for every mutant.
	sel *selection
	// unchanged holds the GOMU_ACTIVE values of the mutants that no run of all
	// tests could tell from the original (see builtPlan.noteUnchanged); nil
	// until such a run has passed.
	unchanged map[int]bool
	// limit is how long a run with a mutant may take, from the time the
	// package's tests take without one.
	limit time.Duration
	// memory bounds the memory of a run with a mutant, in bytes; zero sets no
	// bound.
	memory int64
	// ran is what -test.v says each test took in the baseline.
	ran map[string]time.Duration
	// trial is set while the mutants run in the one copy that the first runs
	// of the tests checked (see run.runTrial).
	trial *trial
}

// mutantLimit returns how long the tests may run with a mutant switched on,
// given how long they took without one: a mutant that makes a loop run for
// ever is noticed long before the configured timeout. A floor keeps a fast
// package from timing out on a slow moment.
func mutantLimit(baseline, configured time.Duration) time.Duration {
	limit := max(10*baseline, minMutantLimit)
	if configured > 0 {
		limit = min(limit, configured)
	}

	return limit
}

// minMutantLimit is the least time a mutant's tests are given.
const minMutantLimit = 2 * time.Second

// plan rewrites and builds the package of g for the members viable. It returns
// nil when the package cannot be handled this way, in which case its mutants
// are run one by one, together with the reason.
func (r *run) plan(g *pkgRun, viable []int, opts ...schemata.Option) (*builtPlan, string) {
	if len(viable) == 0 {
		return nil, ""
	}

	pkg, err := r.e.bc.LoadPackage(g.paths[viable[0]])
	if err != nil {
		return nil, "the package cannot be rewritten: " + err.Error()
	}

	if !r.comparing {
		opts = append(opts, schemata.WithoutValues())
	}

	if tests, tracked := r.e.tracked[g.dir]; tracked && r.selecting {
		opts = append(opts, schemata.WithFunctions(tests))
	}

	inputs := make([]schemata.Input, len(viable))
	for n, k := range viable {
		inputs[n] = schemata.Input{Index: k, Path: g.paths[k], Mutant: r.mutants[g.members[k]]}
	}

	done := r.e.timing.Start("rewrite")
	rewritten, err := schemata.Build(pkg, inputs, opts...)

	done()

	if err != nil {
		return nil, "the package cannot be rewritten: " + strings.TrimPrefix(err.Error(), "schemata: ")
	}

	if len(rewritten.ID) == 0 {
		return nil, "no mutant of the package can be switched at run time"
	}

	if rewritten.Untracked != "" {
		r.e.warnf("Note: results of %s are reused only while the whole package is unchanged, not per function: %s\n",
			g.dir, rewritten.Untracked)
	}

	stage := filepath.Join(r.e.overlay.baseDir, "pkg_"+strconv.FormatInt(r.nextStage.Add(1), 10))

	bin, err := r.compile(g, stage, rewritten)
	if err != nil {
		r.e.stats.buildFailures.Add(1)

		_ = os.RemoveAll(stage)

		return nil, "the package with its mutants switched in does not build: " + err.Error()
	}

	g.stageDir = stage

	return &builtPlan{bin: bin, ids: rewritten.ID, noTests: bin == "", rewritten: rewritten}, ""
}

// firstLine returns the first line of s that is not blank. compile's errors
// carry the whole output of the go command; the first line is the error.
func firstLine(s string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return line
		}
	}

	return s
}

// compile writes the rewritten package into stage and builds its test binary.
// It returns an empty path when the package has no tests.
func (r *run) compile(g *pkgRun, stage string, rewritten *schemata.Plan) (string, error) {
	if err := os.MkdirAll(stage, 0o750); err != nil {
		return "", fmt.Errorf("failed to create the stage directory: %w", err)
	}

	replace := make(map[string]string, len(rewritten.Files)+1)

	n := 0

	for path, content := range rewritten.Files {
		n++

		staged := filepath.Join(stage, strconv.Itoa(n)+"_"+filepath.Base(path))
		if err := os.WriteFile(staged, content, 0o600); err != nil {
			return "", fmt.Errorf("failed to write the rewritten file: %w", err)
		}

		replace[path] = staged
	}

	runtimeFile := filepath.Join(stage, "gomurt.go")
	if err := os.WriteFile(runtimeFile, rewritten.Runtime, 0o600); err != nil {
		return "", fmt.Errorf("failed to write the runtime package: %w", err)
	}

	// A package that exists only in the overlay: the rewritten files import it.
	replace[rewritten.RuntimePath] = runtimeFile

	watcher, staged, err := memoryOverlay(g.dir, g.paths[0], stage)
	if err != nil {
		return "", err
	}

	if watcher != "" {
		replace[watcher] = staged
	}

	overlayPath := filepath.Join(stage, "overlay.json")
	if err := writeOverlay(overlayPath, replace); err != nil {
		return "", err
	}

	r.e.stats.builds.Add(1)

	done := r.e.timing.Start("build")
	bin, output, err := r.e.compileTests(r.ctx, g.dir, overlayPath, stage)

	done()

	if err != nil {
		return "", fmt.Errorf("go test -c failed: %s: %w", firstLine(output), err)
	}

	return bin, nil
}

// baseline runs the tests of the rewritten package with no mutant on, and
// returns that run. When they pass it sets the time limit of the package's
// switched mutants from how long they took.
func (r *run) baseline(g *pkgRun, plan *builtPlan) mutation.Result {
	unmutated := r.unmutatedRun(g, plan)

	var slowest atomic.Int64

	base := r.probe(g.dir, unmutated, &slowest, func() mutation.Result { return r.inSource(g, unmutated) })

	if base.Status == mutation.StatusSurvived {
		r.passed(g, plan, base, time.Duration(slowest.Load())*time.Millisecond)
	}

	return base
}

// probe is Engine.probe for the test binary of run. It leaves in slowest how
// long the longest run in a copy took, in milliseconds.
func (r *run) probe(dir string, run binaryRun, slowest *atomic.Int64, original func() mutation.Result) mutation.Result {
	at := run.dir

	return r.e.probe(r.ctx, dir, r.workers, original, func(dir string) mutation.Result {
		run := run
		run.dir = dir
		run.temp = &r.e.temp
		run.deadline = r.e.readsDeadline(at)

		defer r.e.gate.acquire(r.e.memoryBound(at))()

		start := time.Now()
		done := r.e.timing.Start(PhaseCopy.String())
		res := runTestBinary(r.ctx, run)

		done()

		r.e.stats.phases[PhaseCopy].runs.Add(1)
		r.e.stats.phases[PhaseCopy].nanos.Add(int64(time.Since(start)))

		// Not for the original build, whose passes say nothing of this one.
		if run.active != "" {
			r.e.observe(at, res, false)
		}

		storeMax(slowest, res.ExecutionTime)

		return res
	})
}

// storeMax raises v to n if it is less.
func storeMax(v *atomic.Int64, n int64) {
	for {
		if old := v.Load(); n <= old || v.CompareAndSwap(old, n) {
			return
		}
	}
}

// runSwitched runs the test binary of g with the mutant i, whose ID is id and
// whose site is recorded as key, switched on.
func (r *run) runSwitched(g *pkgRun, plan *builtPlan, i, id, key int) mutation.Result {
	m := r.mutants[i]

	if plan.noTests {
		return mutation.Result{
			Mutant: m,
			Status: mutation.StatusSurvived,
			Output: "no test files",
			Engine: string(ModeSchemata),
		}
	}

	if plan.sel != nil {
		return r.runSelected(g, plan, i, id, key)
	}

	result := r.runBinary(PhaseMutants, binaryRun{
		bin:        plan.bin,
		dir:        g.dir,
		args:       r.testBinArgs,
		active:     plan.rewritten.ActiveValue(id),
		timeout:    plan.limit,
		ownTimeout: r.ownTimeout,
		memory:     plan.memory,
	})

	result.Mutant = m
	result.Engine = string(ModeSchemata)

	return result
}

// runOverlay runs m through its own overlay.
func (e *Engine) runOverlay(ctx context.Context, m mutation.Mutant, timeout time.Duration) mutation.Result {
	if e.overlayRun != nil {
		return e.overlayRun(ctx, m, timeout)
	}

	return e.runMutation(ctx, m, timeout, nil)
}

// verifySample runs a random selection of the mutants that were switched at
// run time through the overlay as well, and keeps the overlay's outcome where
// the two differ.
func (r *run) verifySample(workers int) {
	var switched []int

	for i, res := range r.results {
		if res.Engine == string(ModeSchemata) {
			switched = append(switched, i)
		}
	}

	rand.Shuffle(len(switched), func(a, b int) { switched[a], switched[b] = switched[b], switched[a] })

	if len(switched) > r.e.verify {
		switched = switched[:r.e.verify]
	}

	sched := newScheduler()

	var mu sync.Mutex

	limits := r.overlayLimits(switched)

	for _, i := range switched {
		sched.submit(prioRun, func() {
			if r.ctx.Err() != nil {
				return
			}

			mine := r.results[i]
			theirs := r.e.runOverlay(r.ctx, r.mutants[i], limits[i]())

			// A run cut short says nothing about the mutant.
			if r.ctx.Err() != nil {
				return
			}

			r.e.stats.verified.Add(1)

			// A mutant no test runs is one the overlay's run lets survive.
			if theirs.Status == mine.Status || (mine.Status == mutation.StatusNotCovered && theirs.Status == mutation.StatusSurvived) {
				return
			}

			r.e.stats.mismatches.Add(1)

			mu.Lock()
			defer mu.Unlock()

			fmt.Fprintf(r.e.warn, "Warning: schemata and overlay disagree on %s:%d:%d (%s): schemata %s, overlay %s; using the overlay's result\n",
				r.mutants[i].FilePath, r.mutants[i].Line, r.mutants[i].Column, r.mutants[i].Description, mine.Status, theirs.Status)

			r.results[i] = theirs
		})
	}

	sched.run(workers)
}

// overlayLimits returns, for each of the mutants in indexes, how long it may run
// when built on its own, which "go test" on the original package tells, once per
// package.
func (r *run) overlayLimits(indexes []int) map[int]func() time.Duration {
	byDir := make(map[string]func() time.Duration)
	limits := make(map[int]func() time.Duration, len(indexes))

	for _, i := range indexes {
		path, err := filepath.Abs(r.mutants[i].FilePath)
		if err != nil {
			path = r.mutants[i].FilePath
		}

		g := &pkgRun{dir: filepath.Dir(path), paths: []string{path}}

		if byDir[g.dir] == nil {
			byDir[g.dir] = sync.OnceValue(func() time.Duration {
				base := r.runGoBaseline(g)
				if base.Status != mutation.StatusSurvived {
					return time.Duration(r.timeout) * time.Second
				}

				return r.limit(time.Duration(base.ExecutionTime) * time.Millisecond)
			})
		}

		limits[i] = byDir[g.dir]
	}

	return limits
}
