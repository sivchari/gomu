package execution

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/workspace"
)

// A mutant an earlier run saw killed takes one test to be killed again: one that
// passes without the mutant and fails with it. Where every mutant of a package
// has such a test (see SetPriorKillers), each is tried with it alone, in a copy
// of the module, one process at a time, before anything else of the package
// runs. When all of them kill again, nothing else of the package is run, so that
// a slow test that has nothing to do with them is not waited for. As soon as one
// does not, the package is run as usual for the mutants that are left.
//
// Nothing is taken from the earlier run but the name of the test: it has to pass
// by itself without the mutant, reach the mutant's site there, fail with the
// mutant, pass without it once more, and leave the source directory as it found
// it.

// SetBaselineOptional names the package directories in which the tests need not
// run as a whole when the tests given to SetPriorKillers still kill every
// mutant. A test of such a package that fails without any mutant is then not
// reported, and a mutant lists its killer as the only test that covers it. Nil,
// the default, names none. It has no effect with SetVerify or where tests are
// not selected.
func (e *Engine) SetBaselineOptional(dirs []string) {
	e.baselineOptional = make(map[string]bool, len(dirs))

	for _, dir := range dirs {
		e.baselineOptional[filepath.Clean(dir)] = true
	}
}

// mayKillAlone reports whether the members viable of g may all be decided by
// their killers alone.
func (r *run) mayKillAlone(g *pkgRun, plan *builtPlan, viable []int) bool {
	// Many mutants take longer one at a time than the tests of most packages.
	if !r.selecting || r.e.verify > 0 || !r.e.baselineOptional[g.dir] || plan == nil || plan.noTests ||
		len(viable) == 0 || len(viable) > maxTrialMutants || r.e.isolationOf(g.dir) != nil {
		return false
	}

	return !slices.ContainsFunc(viable, func(k int) bool {
		_, switched := plan.ids[k]

		return !switched || r.e.priorKillers[r.mutants[g.members[k]].ID] == ""
	})
}

// killAlone decides the members viable of g that their killers still kill, and
// returns those left to run.
func (r *run) killAlone(g *pkgRun, plan *builtPlan, viable []int) []int {
	if !r.mayKillAlone(g, plan, viable) {
		return viable
	}

	pool, rel, err := r.e.poolFor(g.dir)
	if err != nil {
		return viable
	}

	before, err := workspace.Take(pool.root, pool.skip)
	if err != nil {
		return viable
	}

	// Each run gets a copy as it was made.
	r.e.setIsolation(g.dir, &isolation{pool: pool, rel: rel})

	defer func() {
		r.e.setIsolation(g.dir, nil)

		// What these runs wrote is judged by the runs that follow.
		if path, err := before.Changed(); err != nil || path != "" {
			r.e.keepSource(g.dir, before)
		}
	}()

	var (
		// passes is what each killer passes by itself without a mutant; nil for
		// one that does not pass so.
		passes = make(map[string]*selection)
		// confirmed are the killers that passed again after they had killed.
		confirmed = make(map[string]bool)
	)

	for n, k := range viable {
		name := r.e.priorKillers[r.mutants[g.members[k]].ID]

		sel, tried := passes[name]
		if !tried {
			sel = r.recordAlone(g, plan, name)
			passes[name] = sel
		}

		result, killed := r.failsAlone(g, plan, sel, name, k)
		// After the failure, so that a test that only passes the first time,
		// for what it leaves outside its copy, is found.
		if killed && !confirmed[name] {
			confirmed[name] = r.passesUnmutated(g, plan, name)
			killed = confirmed[name]
		}

		if path, err := before.Changed(); !killed || err != nil || path != "" {
			return viable[n:]
		}

		g.done[k] = true

		delete(plan.ids, k)
		r.e.stats.switched.Add(1)
		r.e.stats.killerFirst.Add(1)
		r.finish(g.members[k], result)
	}

	return nil
}

// recordAlone runs the test name by itself with no mutant on, recording, and
// returns what it passes, or nil if it does not pass.
func (r *run) recordAlone(g *pkgRun, plan *builtPlan, name string) *selection {
	file := filepath.Join(g.stageDir, "record_alone")
	rc := &recorder{r: r, g: g, plan: plan}
	recording := rc.recordAllRun(file)
	recording.args = append(recording.args, runPattern(name))

	res := r.e.measureMemory(g.dir, func(bound int64) mutation.Result {
		// A run with a higher bound starts a record of its own.
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			return mutation.Result{Status: mutation.StatusError, Error: err.Error()}
		}

		bounded := recording
		bounded.memory = bound

		return r.runBinary(PhaseRecord, bounded)
	})

	// A test that is skipped, or gone, passes the binary too.
	if res.Status != mutation.StatusSurvived || !passedTest(res.Output, name) {
		return nil
	}

	sel, _ := rc.read([]string{name}, file, res)
	if sel == nil {
		return nil
	}

	sel.units[0].took = time.Duration(res.ExecutionTime) * time.Millisecond

	return sel
}

// passesUnmutated reports whether the test name passes by itself with no mutant
// on.
func (r *run) passesUnmutated(g *pkgRun, plan *builtPlan, name string) bool {
	unmutated := r.unmutatedRun(g, plan)
	unmutated.args = append(unmutated.args, runPattern(name))
	unmutated.memory = r.e.memoryBound(g.dir)

	res := r.runBinary(PhaseAlone, unmutated)

	return res.Status == mutation.StatusSurvived && passedTest(res.Output, name)
}

// passedTest reports whether the -test.v output says that the test name passed.
func passedTest(output, name string) bool {
	return strings.Contains("\n"+output, "\n--- PASS: "+name+" (")
}

// failsAlone runs the test name by itself against member k of g, and returns
// the mutant's result and true when the test kills it. sel is what the test
// passes without the mutant (see recordAlone).
func (r *run) failsAlone(g *pkgRun, plan *builtPlan, sel *selection, name string, k int) (mutation.Result, bool) {
	if sel == nil {
		return mutation.Result{}, false
	}

	key := plan.rewritten.Key[k]

	// One that does not reach the mutant can only fail by chance.
	passes := sel.passes[key]
	if len(passes) == 0 {
		return mutation.Result{}, false
	}

	run := r.runBinary(PhaseMutants, binaryRun{
		bin:        plan.bin,
		dir:        g.dir,
		args:       append(slices.Clone(r.testBinArgs), runPattern(name)),
		active:     plan.rewritten.ActiveLimited(plan.ids[k], loopLimit(sel.total[key])),
		timeout:    r.limit(sel.units[0].took),
		ownTimeout: r.ownTimeout,
		memory:     r.e.memoryBound(g.dir),
	})

	run.Mutant = r.mutants[g.members[k]]
	run.Engine = string(ModeSchemata)
	run.KilledBy = name
	run.CoveredBy = []string{name}
	run.Functions = sel.functionsFor(run.Mutant.Function, passes, false)

	return run, run.Status == mutation.StatusKilled
}
