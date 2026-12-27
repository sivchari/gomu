package execution

import (
	"cmp"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/workspace"
)

// Before its mutants, a package's tests run in their directory, which gives the
// verdict and the times the mutants are judged by, in a copy, to see that they
// do there what they do in their directory, and in another one recording what
// each passes. The three run at once, and a package all of whose mutants take
// less time than checking copies for several processes would (see
// run.checkCopies) runs them in one copy, one at a time.

// trialProcesses is how many processes the first runs of a package take when
// they are made at once. With fewer workers they are made in turn.
const trialProcesses = 3

// maxTrialMutants is how many mutants a package may have switched in for its
// first runs to be made at once. More than these cost more than checking copies
// for several processes does, which would only be done a second time.
const maxTrialMutants = 32

// trial is what the first runs of a package leave for its mutants while they
// run in one copy.
type trial struct {
	// budget is how long checking copies for several processes is expected to
	// take (see copyPool.checkTime), which the mutants may take before it pays
	// off.
	budget time.Duration
}

// runTrial makes the first runs of g. It returns the run in the source
// directory and true when the tests pass there as they do in a copy of the
// module, one process at a time of which is then what the package runs in.
// plan.sel is set if the recording run said which test passes what; otherwise
// it has to be made again, alone. When runTrial returns false nothing is
// decided about the package.
func (r *run) runTrial(g *pkgRun, plan *builtPlan) (mutation.Result, bool) {
	var none mutation.Result

	if r.workers < trialProcesses || r.e.isolationOf(g.dir) != nil || len(plan.ids) == 0 || len(plan.ids) > maxTrialMutants {
		return none, false
	}

	pool, rel, err := r.e.poolFor(g.dir)
	if err != nil {
		return none, false
	}

	// A check of copies reads the source around its runs as these do, so the
	// time that takes here is what it will take there.
	start := time.Now()

	before, err := workspace.Take(pool.root, pool.skip)
	if err != nil {
		return none, false
	}

	read := time.Since(start)

	// Tests that ran alone before may have written to the source.
	if kept, ok := r.e.keptSource(g.dir); ok {
		before = kept
	}

	file := filepath.Join(g.stageDir, "record_all")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		return none, false
	}

	// Made while the package was built, unless that failed.
	trees, ok := pool.takeBoth()
	if !ok {
		return none, false
	}

	rc := &recorder{r: r, g: g, plan: plan}
	unmutated := r.unmutatedRun(g, plan)
	p := &probing{
		e: r.e, pool: pool, rel: rel, before: before, ownWrites: map[string]bool{},
		run: func(dir string) mutation.Result {
			inCopy := unmutated
			inCopy.dir = dir
			res := r.runBinary(PhaseCopy, inCopy)
			r.e.observe(g.dir, res, false)

			return res
		},
	}

	var (
		wg                     sync.WaitGroup
		base, copied, recorded mutation.Result
	)

	wg.Go(func() { base = r.inSource(g, unmutated) })
	wg.Go(func() { copied = p.run(filepath.Join(trees[0].Dir(), rel)) })
	wg.Go(func() {
		recording := rc.recordAllRun(file)
		recording.dir = filepath.Join(trees[1].Dir(), rel)
		recorded = r.runBinary(PhaseRecord, recording)
	})
	wg.Wait()

	start = time.Now()

	// Before the copies are put back, and with every run over.
	p.note(trees[:])

	for _, tree := range trees {
		if pool.put(tree, rel) {
			r.e.stats.restored.Add(1)
		}
	}

	if r.ctx.Err() != nil || base.Status != mutation.StatusSurvived || !allAlike(base, []mutation.Result{copied}) {
		r.e.keepSource(g.dir, before)

		return none, false
	}

	// Files of the source that the tests reach by their full paths are not
	// kept apart by copies.
	if reason := p.writesSource(base); reason != "" {
		r.e.isolate(g.dir, pool, rel, reason)

		return none, false
	}

	r.passed(g, plan, base, time.Duration(copied.ExecutionTime)*time.Millisecond)
	r.e.setIsolation(g.dir, &isolation{pool: pool, rel: rel, slots: make(chan struct{}, 1)})

	read += time.Since(start)
	plan.trial = &trial{budget: pool.checkTime(time.Duration(base.ExecutionTime)*time.Millisecond, read, r.workers)}

	// A recording that stopped itself, or did not go as the baseline did, says
	// nothing here (see recorder.together).
	if allAlike(base, []mutation.Result{recorded}) {
		plan.noteUnchanged(file, recorded)

		if names, reason := rc.list(); reason == "" && len(names) > 0 {
			plan.sel, _ = rc.read(names, file, recorded)
		}
	}

	if plan.sel != nil {
		r.e.stats.selected.Add(1)
	}

	return base, true
}

// afterTrial calls next with base, the run in the source directory, once the
// mutants of g can run: in the one copy if they are cheap enough, and in as
// many as the tests allow otherwise.
func (r *run) afterTrial(g *pkgRun, plan *builtPlan, base mutation.Result, next func(mutation.Result)) {
	if plan.sel != nil && r.cheap(g, plan) {
		next(base)

		return
	}

	r.widen(g, plan, next)
}

// warmCopies makes the two copies the first runs of the package in dir take,
// at once, so that they can be made while it is built, where mutants of the
// package will be so few that the runs take them. A larger package copies as it
// goes, since a copy that fails is not tried again.
func (r *run) warmCopies(dir string, mutants int) {
	if !r.selecting || r.workers < trialProcesses || mutants == 0 || mutants > maxTrialMutants || r.e.isolationOf(dir) != nil {
		return
	}

	pool, _, err := r.e.poolFor(dir)
	if err != nil {
		return
	}

	var (
		wg    sync.WaitGroup
		trees [2]*workspace.Tree
	)

	for i := range trees {
		// A tree that cannot be copied is found again, and said, when the
		// copy is taken.
		wg.Go(func() { trees[i], _ = pool.take() })
	}

	wg.Wait()

	pool.mu.Lock()
	defer pool.mu.Unlock()

	for _, tree := range trees {
		if tree != nil {
			pool.free = append(pool.free, tree)
		}
	}
}

// takeBoth takes two copies, or none.
func (p *copyPool) takeBoth() ([2]*workspace.Tree, bool) {
	var trees [2]*workspace.Tree

	for i := range trees {
		tree, err := p.take()
		if err != nil {
			for _, t := range trees[:i] {
				p.put(t, ".")
			}

			return trees, false
		}

		trees[i] = tree
	}

	return trees, true
}

// unmutatedRun is the run of all tests of g with no mutant on, with -test.v.
func (r *run) unmutatedRun(g *pkgRun, plan *builtPlan) binaryRun {
	return binaryRun{
		bin:        plan.bin,
		dir:        g.dir,
		args:       append(slices.Clone(r.testBinArgs), "-test.v"),
		active:     plan.rewritten.ActiveValue(0),
		timeout:    time.Duration(r.timeout) * time.Second,
		ownTimeout: r.ownTimeout,
	}
}

// passed takes from base, a passing run of the tests of g, what the mutants of
// plan are judged by. copied is the longest a run in a copy took.
func (r *run) passed(g *pkgRun, plan *builtPlan, base mutation.Result, copied time.Duration) {
	plan.limit = max(plan.limit, r.limit(max(time.Duration(base.ExecutionTime)*time.Millisecond, copied)))
	plan.memory = r.e.memoryBound(g.dir)
	plan.ran = durations(base.Output)

	r.e.MarkPassed(g.dir)
}

// testLogName starts the names of the files that the runs without a mutant log
// what they read to.
const testLogName = "testlog"

// inSource runs unmutated, the tests of g with no mutant on, in the source
// directory, and notes what they read when they pass.
func (r *run) inSource(g *pkgRun, unmutated binaryRun) mutation.Result {
	log := filepath.Join(g.stageDir, testLogName)
	unmutated.args = append(slices.Clip(unmutated.args), "-test.testlogfile="+log)
	start := time.Now()

	base := r.e.measureMemory(g.dir, func(bound int64) mutation.Result {
		bounded := unmutated
		bounded.memory = bound

		return r.runBinary(PhaseBaseline, bounded)
	})
	r.e.observe(g.dir, base, true)

	if base.Status == mutation.StatusSurvived {
		r.e.noteReads(g.dir, log, start)
	}

	return base
}

// expectedSlack is how many times its budget a package's mutants may be expected
// to take and still be tried one at a time. What is expected is what mutants
// that survive take, and most are killed before all their tests ran.
const expectedSlack = 3

// cheap reports whether the mutants of g look to cost less than checking copies
// for several processes does, so that they are run one at a time in the one the
// first runs checked. runSerially stops doing so if they turn out not to.
func (r *run) cheap(g *pkgRun, plan *builtPlan) bool {
	var cost time.Duration

	for k := range g.members {
		if g.done[k] {
			continue
		}

		// A mutant built on its own costs a build, which workers share.
		if _, switched := plan.ids[k]; !switched {
			return false
		}

		key := plan.rewritten.Key[k]
		if len(plan.sel.passes[key]) > 0 && !r.unchanged(plan, g.members[k], plan.ids[k]) {
			own := plan.sel.startup + time.Duration(expectedCost(plan, key))*time.Millisecond
			// One that alone outlasts the check keeps the others waiting.
			if own > plan.trial.budget {
				return false
			}

			cost += own
		}
	}

	return cost <= expectedSlack*plan.trial.budget
}

// checkCopies finds how several processes of the tests of g are to be kept
// apart (see Engine.probe), and returns the run of the tests in their directory
// that goes with it, after which the mutants of plan are no longer run one at a
// time. No mutant of g may be running: widen comes before any is queued, and
// runSerially holds g.checking.
func (r *run) checkCopies(g *pkgRun, plan *builtPlan) mutation.Result {
	r.e.setIsolation(g.dir, nil)

	unmutated := r.unmutatedRun(g, plan)
	unmutated.memory = plan.memory

	var slowest atomic.Int64

	base := r.probe(g.dir, unmutated, &slowest, func() mutation.Result {
		res := r.runBinary(PhaseBaseline, unmutated)
		r.e.observe(g.dir, res, true)

		return res
	})

	if base.Status == mutation.StatusSurvived {
		plan.limit = max(plan.limit, r.limit(time.Duration(max(base.ExecutionTime, slowest.Load()))*time.Millisecond))
	}

	plan.trial = nil

	return base
}

// widen checks copies for the mutants of g, and calls next with the run of the
// tests in their directory once they can run.
func (r *run) widen(g *pkgRun, plan *builtPlan, next func(mutation.Result)) {
	base := r.checkCopies(g, plan)

	// The tests record again where the first recording did not say which test
	// passes what, which takes a run for each and so as many copies as may be,
	// and where they disturb each other, as they may have while they recorded.
	s := r.e.isolationOf(g.dir)
	apart := s != nil && s.pool != nil && s.slots == nil

	if base.Status != mutation.StatusSurvived || (apart && plan.sel != nil) {
		next(base)

		return
	}

	r.recordThen(g, plan, func(sel *selection) {
		plan.sel = sel

		next(base)
	})
}

// runSerially runs the switched mutants of g one at a time, and calls release
// after each. Once they have taken more than a check of copies for several
// processes costs, the check is made and the rest are queued.
func (r *run) runSerially(g *pkgRun, plan *builtPlan, release func()) {
	budget := plan.trial.budget
	rest := r.switched(g, plan)

	// The cheapest first: what is left when the budget is spent is then what
	// profits most from running at once.
	slices.SortStableFunc(rest, func(a, b switched) int { return cmp.Compare(a.cost, b.cost) })

	var spent time.Duration

	for n, m := range rest {
		// No check beside a mutant built on its own: go on one at a time
		// until none runs, rather than wait for it.
		if spent > budget && len(rest)-n > 1 && r.ctx.Err() == nil && g.checking.TryLock() {
			one := r.e.isolationOf(g.dir)
			r.checkCopies(g, plan)

			decided := r.e.isolationOf(g.dir) != nil
			if !decided {
				// A check that did not get as far as to decide, as when the
				// tests fail by then, leaves the one copy: without it the
				// mutants would run in the source directory, all at once.
				r.e.setIsolation(g.dir, one)
			}

			g.checking.Unlock()

			if decided {
				for _, m := range rest[n:] {
					r.submitSwitched(g, plan, m, release)
				}

				return
			}

			budget = math.MaxInt64
		}

		start := time.Now()

		r.runOne(g, plan, m, release)

		spent += time.Since(start)
	}
}
