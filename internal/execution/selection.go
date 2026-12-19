package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

// Test selection: a mutant is run only against the tests that run its code.
//
// The test binary of a package is run once for each of its tests, alone, with
// the runtime of the rewritten package recording the sites that run passes
// (see schemata.Record). A mutant is then run against the tests that passed
// its site, one at a time and shortest first, each in a process of its own,
// and the first to fail kills it. A mutant whose site no test passes is not
// run at all.
//
// A test is a unit of the test binary that "go test" runs by itself: a Test
// function, an Example with an output comment, or a Fuzz target, whose seed
// corpus is what runs. Benchmarks do not run. Running every test alone makes
// the verdict a function of that test only: a test that needs the state of an
// earlier test fails alone, and then selection is off for the package; one that
// passes alone passes with the same code in the same process every time.
const (
	// loopFactor and loopFloor decide when a run that has a mutant on stops by
	// itself: once the mutant's site has been passed more often than
	// loopFactor times what the test did without the mutant, and at least
	// loopFloor times. A mutant that changes how often a site runs by a factor
	// of a hundred is not one a test is expected to judge, and a site passed a
	// million times takes some milliseconds, far less than the timeout.
	loopFactor = 100
	loopFloor  = 1_000_000
)

// unit is one test of a package's test binary.
type unit struct {
	name string
	// took is how long it ran alone, with recording on.
	took time.Duration
}

// pass is how often a unit passed a site.
type pass struct {
	unit  int // index into selection.units
	count int64
}

// selection is what the units of a package pass.
type selection struct {
	units []unit
	// passes maps a key of schemata.Plan.Key to the units that pass it,
	// shortest first. A key passed outside any test (init, TestMain) lists
	// every unit, since every unit runs that code.
	passes map[int][]pass
}

// newSelection combines the records of the units. records[i] is the record of
// units[i].
func newSelection(units []unit, records []*schemata.Record) *selection {
	order := make([]int, len(units))
	for i := range order {
		order[i] = i
	}

	slices.SortStableFunc(order, func(a, b int) int {
		if c := int(units[a].took - units[b].took); c != 0 {
			return c
		}

		return strings.Compare(units[a].name, units[b].name)
	})

	sorted := make([]unit, len(units))
	recs := make([]*schemata.Record, len(units))

	for n, i := range order {
		sorted[n], recs[n] = units[i], records[i]
	}

	sel := &selection{units: sorted, passes: make(map[int][]pass)}

	global := make(map[int]bool)

	for _, rec := range recs {
		for key := range rec.Global {
			global[key] = true
		}
	}

	for n, rec := range recs {
		for key, count := range rec.Count {
			if count > 0 && !global[key] {
				sel.passes[key] = append(sel.passes[key], pass{unit: n, count: count})
			}
		}
	}

	for key := range global {
		for n, rec := range recs {
			sel.passes[key] = append(sel.passes[key], pass{unit: n, count: rec.Count[key]})
		}
	}

	return sel
}

// names returns the names of the units in ps.
func (s *selection) names(ps []pass) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = s.units[p.unit].name
	}

	return out
}

// unitName matches what -test.list prints for a unit.
var unitName = regexp.MustCompile(`^(Test|Example|Fuzz)\S*$`)

// parseUnits returns the unit names in the output of -test.list.
func parseUnits(output string) []string {
	var names []string

	for line := range strings.SplitSeq(output, "\n") {
		if line = strings.TrimSpace(line); unitName.MatchString(line) && !slices.Contains(names, line) {
			names = append(names, line)
		}
	}

	return names
}

// runPattern is the -test.run flag that runs the unit name and no other.
func runPattern(name string) string {
	return "-test.run=^" + regexp.QuoteMeta(name) + "$"
}

// selectionBlocker returns why the flags of the run leave the choice of tests
// to the user, or "" if gomu may choose.
func selectionBlocker(testArgs []string) string {
	for _, name := range []string{"run", "skip", "fuzz", "bench", "list"} {
		if buildflags.HasTestFlag(testArgs, name) {
			return "the test flag -" + name + " selects tests itself"
		}
	}

	return ""
}

// recorder is the recording of one package.
type recorder struct {
	r    *run
	g    *pkgRun
	plan *builtPlan

	units   []unit
	records []*schemata.Record

	mu     sync.Mutex
	failed string
	left   atomic.Int64
	done   func(*selection)
}

// recordThen records which sites each test of g passes, and then calls done,
// from a job of the scheduler, with the selection, or nil if the tests cannot
// be chosen from. Nothing runs before done.
func (r *run) recordThen(g *pkgRun, plan *builtPlan, done func(*selection)) {
	rc := &recorder{r: r, g: g, plan: plan, done: done}

	r.sched.submit(prioRun, func() {
		if r.ctx.Err() != nil {
			done(nil)

			return
		}

		names, reason := rc.list()
		if reason != "" {
			rc.giveUp(reason)
			done(nil)

			return
		}

		if len(names) == 0 {
			done(nil)

			return
		}

		rc.units = make([]unit, len(names))
		rc.records = make([]*schemata.Record, len(names))
		rc.left.Store(int64(len(names)))

		for i, name := range names {
			rc.units[i].name = name

			r.sched.submit(prioRun, func() { rc.record(i) })
		}
	})
}

// list returns the names of the tests of the package, or why they cannot be
// listed.
func (rc *recorder) list() ([]string, string) {
	res := runTestBinary(rc.r.ctx, binaryRun{
		bin:        rc.plan.bin,
		dir:        rc.g.dir,
		args:       append(slices.Clone(rc.r.testBinArgs), "-test.list=."),
		active:     rc.plan.rewritten.ActiveValue(0),
		timeout:    time.Duration(rc.r.timeout) * time.Second,
		ownTimeout: rc.r.ownTimeout,
	})

	if res.Status != mutation.StatusSurvived {
		return nil, "the tests cannot be listed (" + string(res.Status) + ")"
	}

	return parseUnits(res.Output), ""
}

// record runs unit i alone and reads what it passed. The last unit to finish
// completes the selection.
func (rc *recorder) record(i int) {
	defer func() {
		if rc.left.Add(-1) == 0 {
			rc.finish()
		}
	}()

	if rc.r.ctx.Err() != nil || rc.failure() != "" {
		return
	}

	name := rc.units[i].name
	file := filepath.Join(rc.g.stageDir, "record_"+strconv.Itoa(i))

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		rc.fail("cannot create the record: " + err.Error())

		return
	}

	res := runTestBinary(rc.r.ctx, binaryRun{
		bin:        rc.plan.bin,
		dir:        rc.g.dir,
		args:       append(slices.Clone(rc.r.testBinArgs), runPattern(name)),
		record:     rc.plan.rewritten.RecordValue(file),
		timeout:    time.Duration(rc.r.timeout) * time.Second,
		ownTimeout: rc.r.ownTimeout,
	})

	if rc.r.ctx.Err() != nil {
		return
	}

	if res.Status != mutation.StatusSurvived {
		rc.fail(fmt.Sprintf("%s does not pass when it runs alone (%s)", name, res.Status))

		return
	}

	rec, err := schemata.ReadRecord(file)
	if err != nil {
		rc.fail(err.Error())

		return
	}

	rc.units[i].took = time.Duration(res.ExecutionTime) * time.Millisecond
	rc.records[i] = rec

	_ = os.Remove(file)
}

func (rc *recorder) fail(reason string) {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	if rc.failed == "" {
		rc.failed = reason
	}
}

func (rc *recorder) failure() string {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	return rc.failed
}

// finish hands the selection on, once every unit has run.
func (rc *recorder) finish() {
	if rc.r.ctx.Err() != nil {
		rc.done(nil)

		return
	}

	if reason := rc.failure(); reason != "" {
		rc.giveUp(reason)
		rc.done(nil)

		return
	}

	rc.r.e.stats.selected.Add(1)
	rc.done(newSelection(rc.units, rc.records))
}

// giveUp says why every test of the package runs for every mutant.
func (rc *recorder) giveUp(reason string) {
	rc.r.e.stats.selectionFailures.Add(1)
	rc.r.e.warnf("Warning: every test runs for each mutant of %s: %s\n", rc.g.dir, reason)
}

// loopLimit returns how often a run may pass the site of its mutant when the
// test passed it count times without one.
func loopLimit(count int64) int64 {
	return max(loopFloor, loopFactor*count)
}

// runSelected runs the tests that pass key against the mutant id, one at a
// time, and stops at the first that fails. With no test to run the mutant is
// not covered.
func (r *run) runSelected(g *pkgRun, plan *builtPlan, i, id, key int) mutation.Result {
	sel := plan.sel
	m := r.mutants[i]
	passes := sel.passes[key]

	result := mutation.Result{
		Mutant:    m,
		Engine:    string(ModeSchemata),
		CoveredBy: sel.names(passes),
	}

	if len(passes) == 0 {
		result.Status = mutation.StatusNotCovered

		r.e.stats.notCovered.Add(1)

		return result
	}

	var took time.Duration

	for _, p := range passes {
		took += sel.units[p.unit].took
	}

	budget := r.limit(took)
	start := time.Now()

	for _, p := range passes {
		remaining := budget - time.Since(start)
		if remaining <= 0 {
			result.Status = mutation.StatusTimedOut
			result.Error = errTimedOut

			return result
		}

		name := sel.units[p.unit].name

		run := runTestBinary(r.ctx, binaryRun{
			bin:        plan.bin,
			dir:        g.dir,
			args:       append(slices.Clone(r.testBinArgs), runPattern(name)),
			active:     plan.rewritten.ActiveLimited(id, loopLimit(p.count)),
			timeout:    remaining,
			ownTimeout: r.ownTimeout,
		})

		result.ExecutionTime += run.ExecutionTime

		if run.Status == mutation.StatusSurvived {
			continue
		}

		run.Mutant = m
		run.Engine = result.Engine
		run.CoveredBy = result.CoveredBy
		run.ExecutionTime = result.ExecutionTime

		if run.Status == mutation.StatusKilled {
			run.KilledBy = name
		}

		return run
	}

	result.Status = mutation.StatusSurvived

	return result
}
