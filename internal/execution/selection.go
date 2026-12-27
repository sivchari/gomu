package execution

import (
	"cmp"
	"fmt"
	"maps"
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
// The test binary of a package is run once, with all its tests, with the
// runtime of the rewritten package recording the sites that run passes and the
// test each pass is part of, which it reads from the stack (see
// schemata.Record). When a pass cannot be given to a test, because a helper
// function writes the subtest it runs in, the tests are run one by one
// instead, and what each passes is what that process passes.
//
// A mutant is then run, in one process, against the tests that passed its site
// ("-test.run ^(A|B)$"), which run in the order of the test binary and stop at
// the first failure; that test killed it. A mutant whose site no test passes is
// not run at all. A site passed outside any test (init, TestMain, a goroutine,
// a process a test started) or very often is passed by every test.
//
// Where those tests take very different times, the quick ones run in processes
// of their own first (see selection.stages), so that a mutant they catch does
// not wait for a slow test that comes before them in the binary. They can only
// decide that a mutant is caught: when they pass, the run of all the tests that
// reach the mutant follows as described above, so a mutant survives exactly
// what it would have to survive without them. A failure among them counts only
// if the same tests pass in that process without the mutant.
//
// A test that does not pass when it is recorded alone, such as one that needs
// another, is taken to reach every site. It runs after the chosen ones, with
// all tests, which is the only run it is known to pass in: a mutant those
// leave alive runs against the whole suite.
//
// A test is a unit of the test binary that "go test" runs by itself: a Test
// function, an Example with an output comment, or a Fuzz target, whose seed
// corpus is what runs. Benchmarks do not run.
//
// The run of all tests also says which mutants' expressions gave another value
// than the original's (see schemata.Plan.Compared). Where one never did, in any
// test or outside them, the whole process takes the same steps with the mutant
// on, so it survives without a run, unless a test killed it in an earlier one;
// it remains covered by every test that passes its site. Where it did, in
// whichever test, every test that passes the site runs: a test that sees
// another value may only leave behind what a later one fails on.
//
// Recording the tests together does not show that each passes alone, which the
// selected tests will have to: when a test is found to have killed a mutant,
// it is run alone with no mutant on, once, and if it fails then the mutant is
// run against every test. What remains is a state that a test that does not
// reach the mutant leaves for one that does: a mutant that only such a test
// would have told from the original survives.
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

// What it takes for some of the tests of a mutant to run ahead of the others.
const (
	// quickShare is how small a part of the time they take: each at most
	// 1/quickShare of the time of the longest test, and together at most that
	// part of the time of all.
	quickShare = 8
	// A run that they end saves the time of the others, which has to be worth
	// a process: at least minSkipped, and startupsSkipped times what a process
	// takes that runs no test.
	minSkipped      = 100 * time.Millisecond
	startupsSkipped = 10
)

// unit is one test of a package's test binary.
type unit struct {
	name string
	// took is how long it ran alone, with recording on, which includes what
	// the first test of a process pays for all. In a selection recorded from
	// one run of all tests it is what -test.v says the test took in it.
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
	// total is how often a key was passed by all units together.
	total map[int]int64
	// recordedTogether is set when the units ran in one process, so that it is
	// not known that each of them passes alone.
	recordedTogether bool
	// failedTogether names the tests that failed in the run that was to record
	// all units together.
	failedTogether []string
	// ran is what -test.v says each unit took in the baseline, without
	// recording; it is set where the units were recorded one by one.
	ran map[string]time.Duration
	// funcs says which functions of the package each unit entered, when the
	// package was rewritten to record that.
	funcs *unitFuncs
	// startup is how long a process of the test binary takes that runs no
	// test, TestMain included.
	startup time.Duration
	// unrecorded names the tests that did not pass while recorded alone, which
	// are not among units: what they pass is not known.
	unrecorded []string

	mu    sync.Mutex
	alone map[string]*aloneCheck
	// together is the same for the tests that run ahead of the others, by
	// their -test.run flag.
	together map[string]*aloneCheck
}

// aloneCheck is whether a unit, or the units of one process, pass with no
// mutant on, found out once.
type aloneCheck struct {
	once sync.Once
	ok   bool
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

	sel := &selection{
		units: sorted, passes: make(map[int][]pass), total: make(map[int]int64),
		alone: make(map[string]*aloneCheck), together: make(map[string]*aloneCheck),
	}

	global := make(map[int]bool)

	for _, rec := range recs {
		for key := range rec.Global {
			global[key] = true
		}
	}

	for n, rec := range recs {
		for key, count := range rec.Count {
			sel.total[key] += count

			if count > 0 && !global[key] {
				sel.passes[key] = append(sel.passes[key], pass{unit: n, count: count})
			}
		}

		// What a process a test started passed, the test passed.
		for key := range rec.Descendant {
			if rec.Count[key] == 0 && !global[key] {
				sel.passes[key] = append(sel.passes[key], pass{unit: n})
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

// newSingleSelection combines the record of one run of all units together,
// which says from which unit each site was passed.
func newSingleSelection(units []unit, rec *schemata.Record) *selection {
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
	index := make(map[string]int, len(units))

	for n, i := range order {
		sorted[n] = units[i]
		index[units[i].name] = n
	}

	sel := &selection{
		units: sorted, passes: make(map[int][]pass), total: rec.Count,
		recordedTogether: true, alone: make(map[string]*aloneCheck), together: make(map[string]*aloneCheck),
	}

	// An entry into a function that is passed from a subtest no one names is
	// every unit's too; it does not stop the units from being told apart, as a
	// site does.
	everyone := func(key int) bool {
		return rec.Global[key] || rec.Hot[key] || rec.Descendant[key] || rec.Ambiguous[key]
	}

	for key := range rec.Count {
		if everyone(key) {
			for n := range sorted {
				sel.passes[key] = append(sel.passes[key], pass{unit: n})
			}

			continue
		}

		for n := range sorted {
			if rec.Units[key][sorted[n].name] {
				sel.passes[key] = append(sel.passes[key], pass{unit: n})
			}
		}
	}

	for key := range rec.Descendant {
		if rec.Count[key] == 0 {
			for n := range sorted {
				sel.passes[key] = append(sel.passes[key], pass{unit: n})
			}
		}
	}

	return sel
}

// unitFuncs is which functions of a package each of its units entered.
type unitFuncs struct {
	// byUnit[n] are the names of the functions unit n entered, sorted.
	byUnit [][]string
	// all are the functions any unit entered, sorted.
	all []string
	// known are the functions the package was rewritten to record.
	known map[string]bool
}

// trackFunctions works out from the passes which functions each unit enters.
// The function names[i] is entered when key first+i is passed.
func (s *selection) trackFunctions(first int, names []string) {
	if len(names) == 0 {
		return
	}

	f := &unitFuncs{byUnit: make([][]string, len(s.units)), known: make(map[string]bool, len(names))}

	for key, ps := range s.passes {
		if key < first || key-first >= len(names) {
			continue
		}

		name := names[key-first]

		for _, p := range ps {
			f.byUnit[p.unit] = append(f.byUnit[p.unit], name)
		}
	}

	for _, name := range names {
		f.known[name] = true
	}

	entered := make(map[string]bool)

	for _, fns := range f.byUnit {
		slices.Sort(fns)

		for _, name := range fns {
			entered[name] = true
		}
	}

	// An unrecorded test may enter any of them.
	if len(s.unrecorded) > 0 {
		entered = f.known
	}

	f.all = slices.Sorted(maps.Keys(entered))
	s.funcs = f
}

// functionsFor returns the keys of the functions the verdict of a mutant in the
// function own depends on: own itself when it has a key, and every function
// entered by the units in passes. With no unit the mutant is not run by any,
// and with everyone it is run by all: both depend on everything any unit
// enters, since what no test enters now another test might. It returns nil when
// the functions were not recorded.
func (s *selection) functionsFor(own string, passes []pass, everyone bool) []string {
	if s.funcs == nil {
		return nil
	}

	set := make(map[string]bool)

	if s.funcs.known[own] {
		set[own] = true
	}

	if everyone || len(passes) == 0 {
		for _, name := range s.funcs.all {
			set[name] = true
		}
	} else {
		for _, p := range passes {
			for _, name := range s.funcs.byUnit[p.unit] {
				set[name] = true
			}
		}
	}

	out := slices.Sorted(maps.Keys(set))
	if out == nil {
		out = []string{}
	}

	return out
}

// expected returns how long one process that runs the units of passes should
// take without a mutant. Where every unit was recorded alone, that is what each
// took in the baseline and, once, the longest any of them took alone, which
// holds whatever the first test of a process pays for all.
func (s *selection) expected(passes []pass) time.Duration {
	var sum, alone, ran time.Duration

	known := true

	for _, p := range passes {
		u := s.units[p.unit]
		sum += u.took
		alone = max(alone, u.took)

		// -test.v rounds to a hundredth of a second.
		took, ok := s.ran[u.name]
		ran += took + 5*time.Millisecond
		known = known && ok
	}

	if s.recordedTogether || !known {
		return sum
	}

	return alone + ran
}

// took is how long unit i is known to take without recording, as far as that
// was measured.
func (s *selection) took(i int) time.Duration {
	if took, ok := s.ran[s.units[i].name]; ok {
		return took
	}

	return s.units[i].took
}

// stages returns the parts of passes to run ahead of all of them, quickest
// first, no unit in more than one. It returns none unless the times differ
// enough for an early end to save more than the processes cost.
func (s *selection) stages(passes []pass) [][]pass {
	byTime := slices.Clone(passes)
	slices.SortStableFunc(byTime, func(a, b pass) int { return cmp.Compare(s.took(a.unit), s.took(b.unit)) })

	worth := max(minSkipped, startupsSkipped*s.startup)

	// The quick part of all the tests, then the quick part of that part.
	var ends []int

	for n := len(byTime); n > 0; {
		var total time.Duration
		for _, p := range byTime[:n] {
			total += s.took(p.unit)
		}

		longest := s.took(byTime[n-1].unit)

		var quick time.Duration

		m := 0
		for ; m < n; m++ {
			took := s.took(byTime[m].unit)
			if took > longest/quickShare || quick+took > total/quickShare {
				break
			}

			quick += took
		}

		if m == 0 || total-quick < worth {
			break
		}

		ends = append(ends, m)
		n = m
	}

	slices.Reverse(ends)

	stages := make([][]pass, len(ends))
	start := 0

	for i, end := range ends {
		stages[i] = byTime[start:end]
		start = end
	}

	return stages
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
	// startup is how long the run that listed the tests took.
	startup time.Duration

	mu     sync.Mutex
	failed string
	left   atomic.Int64
	done   func(*selection)
	// failedTogether is what the selection gets as failedTogether.
	failedTogether []string
}

// recordThen records which sites each test of g passes, and then calls done,
// from a job of the scheduler, with the selection, or nil if the tests cannot
// be chosen from. Nothing runs before done.
func (r *run) recordThen(g *pkgRun, plan *builtPlan, done func(*selection)) {
	rc := &recorder{r: r, g: g, plan: plan, done: done}

	r.sched.submitCost(prioRun, costFirst, func() {
		if r.ctx.Err() != nil || g.baselineFailed.Load() {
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

		if sel, reason := rc.together(names); sel != nil {
			r.e.stats.selected.Add(1)
			done(sel)

			return
		} else if reason != "" {
			r.e.stats.recordedEach.Add(1)
			r.e.noteEach(g.dir, reason)
		}

		rc.units = make([]unit, len(names))
		rc.records = make([]*schemata.Record, len(names))
		rc.left.Store(int64(len(names)))

		for i, name := range names {
			rc.units[i].name = name

			r.sched.submitCost(prioRun, costFirst, func() { rc.record(i) })
		}
	})
}

// together runs every test of the package in one process, in recording mode,
// and returns the selection it gives. It returns the reason instead when the
// run cannot say which test passed which site, and the tests have to be run one
// by one.
func (rc *recorder) together(names []string) (*selection, string) {
	file := filepath.Join(rc.g.stageDir, "record_all")

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		return nil, "cannot create the record: " + err.Error()
	}

	res := rc.r.runBinary(PhaseRecord, rc.recordAllRun(file))

	if rc.r.ctx.Err() != nil {
		return nil, ""
	}

	rc.plan.noteUnchanged(file, res)

	for _, m := range failedTest.FindAllStringSubmatch(res.Output, -1) {
		rc.failedTogether = append(rc.failedTogether, m[1])
	}

	return rc.read(names, file, res)
}

// recordAllRun is the run of every test of the package that records in file
// what they pass.
func (rc *recorder) recordAllRun(file string) binaryRun {
	// Only a run that goes to the end says which mutants no test tells apart.
	record := rc.plan.rewritten.RecordStopValue(file)
	if rc.plan.unchanged == nil && len(rc.plan.rewritten.Compared) > 0 {
		record = rc.plan.rewritten.RecordValue(file)
	}

	return binaryRun{
		bin:        rc.plan.bin,
		dir:        rc.g.dir,
		args:       append(slices.Clone(rc.r.testBinArgs), "-test.v"),
		record:     record,
		timeout:    time.Duration(rc.r.timeout) * time.Second,
		ownTimeout: rc.r.ownTimeout,
	}
}

// read returns the selection that res, the run of recordAllRun for file, gives
// the tests names, or the reason it gives none.
func (rc *recorder) read(names []string, file string, res mutation.Result) (*selection, string) {
	// A run that stopped itself says below what it stopped for.
	if res.Status != mutation.StatusSurvived && res.ExitCode != schemata.RecordStopExitCode {
		return nil, "the tests do not pass with the sites recorded (" + string(res.Status) + ")"
	}

	rec, err := schemata.ReadRecord(file)
	if err != nil {
		return nil, err.Error()
	}

	for key := range rec.Ambiguous {
		if first := rc.plan.rewritten.FuncFirst; first == 0 || key < first {
			return nil, "a test of the package runs code from a subtest that is not written in the test itself"
		}
	}

	known := make(map[string]bool, len(names))
	for _, n := range names {
		known[n] = true
	}

	for _, units := range rec.Units {
		for name := range units {
			if !known[name] {
				return nil, name + " is not a test of the binary"
			}
		}
	}

	took := durations(res.Output)
	units := make([]unit, len(names))

	for i, n := range names {
		units[i] = unit{name: n, took: took[n]}
	}

	_ = os.Remove(file)

	sel := newSingleSelection(units, rec)
	sel.ran, sel.startup = rc.plan.ran, rc.startup
	sel.trackFunctions(rc.plan.rewritten.FuncFirst, rc.plan.rewritten.Funcs)

	return sel, ""
}

// testTime matches the line of a test or subtest that ran, with how long it
// took.
var testTime = regexp.MustCompile(`(?m)^ *--- (?:PASS|FAIL|SKIP): (\S+) \(([0-9.]+)s\)`)

// durations returns how long each top-level test of the -test.v output took.
// The time a test reports ends before its parallel subtests run, so it took at
// least what its subtests took together.
func durations(output string) map[string]time.Duration {
	reported := make(map[string]time.Duration)

	for _, m := range testTime.FindAllStringSubmatch(output, -1) {
		if secs, err := strconv.ParseFloat(m[2], 64); err == nil {
			reported[m[1]] = time.Duration(secs * float64(time.Second))
		}
	}

	out := make(map[string]time.Duration)
	below := make(map[string]time.Duration)

	// Backwards in order, a subtest comes before the tests it is part of.
	for _, name := range slices.Backward(slices.Sorted(maps.Keys(reported))) {
		took := max(reported[name], below[name])

		parent := name
		for i := strings.LastIndexByte(parent, '/'); i >= 0; i = strings.LastIndexByte(parent, '/') {
			parent = parent[:i]

			// A name may hold a slash of its own, so not every prefix is a test.
			if _, ran := reported[parent]; ran {
				break
			}
		}

		if parent == name {
			out[name] = took
		} else {
			below[parent] += took
		}
	}

	return out
}

// list returns the names of the tests of the package, or why they cannot be
// listed.
func (rc *recorder) list() ([]string, string) {
	res := rc.r.runBinary(PhaseList, binaryRun{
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

	rc.startup = time.Duration(res.ExecutionTime) * time.Millisecond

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

	if rc.r.ctx.Err() != nil || rc.g.baselineFailed.Load() || rc.failure() != "" {
		return
	}

	name := rc.units[i].name
	file := filepath.Join(rc.g.stageDir, "record_"+strconv.Itoa(i))

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		rc.fail("cannot create the record: " + err.Error())

		return
	}

	res := rc.r.runBinary(PhaseRecord, binaryRun{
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

	switch res.Status {
	case mutation.StatusSurvived:
	case mutation.StatusKilled, mutation.StatusTimedOut:
		// Left without a record, which finish goes by.
		rc.r.e.warnf("Warning: %s does not pass when it is recorded alone (%s); it runs with all tests of %s for the mutants the others leave alive\n",
			name, res.Status, rc.g.dir)

		return
	default:
		rc.fail(fmt.Sprintf("%s cannot be run alone (%s)", name, res.Status))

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
	if rc.r.ctx.Err() != nil || rc.g.baselineFailed.Load() {
		rc.done(nil)

		return
	}

	if reason := rc.failure(); reason != "" {
		rc.giveUp(reason)
		rc.done(nil)

		return
	}

	rc.r.e.stats.selected.Add(1)

	var unrecorded []string

	units := make([]unit, 0, len(rc.units))
	records := make([]*schemata.Record, 0, len(rc.units))

	for i, rec := range rc.records {
		if rec == nil {
			unrecorded = append(unrecorded, rc.units[i].name)

			continue
		}

		units, records = append(units, rc.units[i]), append(records, rec)
	}

	sel := newSelection(units, records)
	sel.ran, sel.startup, sel.unrecorded = rc.plan.ran, rc.startup, unrecorded
	sel.failedTogether = rc.failedTogether
	sel.trackFunctions(rc.plan.rewritten.FuncFirst, rc.plan.rewritten.Funcs)

	rc.done(sel)
}

// noteUnchanged keeps in p the compared mutants whose values res, a run of
// every test in one process that recorded in file, saw to be the original's
// every time. A run that did not pass may not have got to the end, and says
// nothing; one that does takes out what an earlier one left in.
func (p *builtPlan) noteUnchanged(file string, res mutation.Result) {
	if res.Status != mutation.StatusSurvived {
		return
	}

	rec, err := schemata.ReadRecord(file)
	if err != nil {
		return
	}

	if p.unchanged == nil {
		p.unchanged = maps.Clone(p.rewritten.Compared)
	}

	maps.DeleteFunc(p.unchanged, func(id int, _ bool) bool { return rec.Differ[id] })
}

// giveUp says why every test of the package runs for every mutant.
func (rc *recorder) giveUp(reason string) {
	rc.r.e.stats.selectionFailures.Add(1)
	rc.r.e.warnf("Warning: every test runs for each mutant of %s: %s\n", rc.g.dir, reason)
}

// selectedLimit returns how long a run of selected tests may take, which should
// take took without a mutant (see selection.expected). A part of the tests
// cannot need more than all of them, whose time without a mutant is known, so
// that bounds the limit. The process is given, on top, the time it takes to
// reach its first test, which TestMain may make long.
func (r *run) selectedLimit(plan *builtPlan, took time.Duration) time.Duration {
	limit := r.limit(took)
	if plan.sel != nil {
		limit += plan.sel.startup
	}

	if plan.limit > 0 {
		limit = min(limit, plan.limit)
	}

	return limit
}

// loopLimit returns how often a run may pass the site of its mutant when the
// test passed it count times without one.
func loopLimit(count int64) int64 {
	return max(loopFloor, loopFactor*count)
}

// unchanged reports whether the mutant i, whose ID is id, survives without a
// run: its expression never had another value than the original's, and no
// earlier run saw a test kill it, which would outweigh one recording.
func (r *run) unchanged(plan *builtPlan, i, id int) bool {
	return plan.unchanged[id] && r.e.priorKillers[r.mutants[i].ID] == ""
}

// runSelected runs the tests that pass key against the mutant id, in one
// process, which ends at the first that fails, after the quick ones among them
// if those are worth running ahead. With no test to run the mutant is not
// covered, and one that no run can tell from the original survives.
func (r *run) runSelected(g *pkgRun, plan *builtPlan, i, id, key int) mutation.Result {
	sel := plan.sel
	m := r.mutants[i]
	passes := sel.passes[key]

	result := mutation.Result{
		Mutant:    m,
		Engine:    string(ModeSchemata),
		CoveredBy: append(sel.names(passes), sel.unrecorded...),
		Functions: sel.functionsFor(m.Function, passes, false),
	}

	if len(passes) == 0 && len(sel.unrecorded) == 0 {
		result.Status = mutation.StatusNotCovered

		r.e.stats.notCovered.Add(1)

		return result
	}

	if r.unchanged(plan, i, id) {
		result.Status = mutation.StatusSurvived

		r.e.stats.unchanged.Add(1)

		return result
	}

	// Where the chosen tests would be none, or all there are records of, only
	// the whole suite is left to say.
	if len(sel.unrecorded) > 0 && (len(passes) == 0 || len(passes) == len(sel.units)) {
		return r.runEverything(g, plan, result, id)
	}

	names := sel.names(passes)

	if decided, ok := r.killerFirst(g, plan, id, key, result, names); ok {
		return decided
	}

	early, spent, ok := r.quickFirst(g, plan, id, key, result, passes)
	if ok {
		return early
	}

	// The tests that reach the mutant run in one process, in the order the
	// test binary has them, so a test sees what the ones before it left.
	args := slices.Clone(r.testBinArgs)

	// A test may get to the mutant only after one that is left out here, so a
	// run of some of the tests says whether it did.
	var reached string

	if len(passes) < len(sel.units) {
		args = append(args, runPatternOf(names))
		reached = filepath.Join(g.stageDir, "reached_"+strconv.Itoa(id))
	}

	run := r.runBinary(PhaseMutants, binaryRun{
		bin:        plan.bin,
		dir:        g.dir,
		args:       args,
		active:     plan.rewritten.ActiveReporting(id, loopLimit(sel.total[key]), reached),
		timeout:    r.selectedLimit(plan, sel.expected(passes)),
		ownTimeout: r.ownTimeout,
		memory:     plan.memory,
	})

	run.Mutant = m
	run.Engine = result.Engine
	run.CoveredBy = result.CoveredBy
	run.Functions = result.Functions
	run.ExecutionTime += spent

	// Removing the file succeeds only where the run made it.
	missed := reached != "" && os.Remove(reached) != nil

	if run.Status == mutation.StatusSurvived && (missed || len(sel.unrecorded) > 0) {
		return r.runEverything(g, plan, run, id)
	}

	if run.Status == mutation.StatusKilled {
		run.KilledBy = killer(names, run.Output)

		if !r.standsAlone(g, plan, run.KilledBy, names) {
			return r.runEverything(g, plan, run, id)
		}
	}

	return run
}

// quickFirst runs the stages of passes against the mutant id, each in a process
// of its own. It returns the mutant's result and true when the tests of one did
// not pass and do pass without the mutant. spent is how long the processes with
// the mutant on ran, in milliseconds.
func (r *run) quickFirst(g *pkgRun, plan *builtPlan, id, key int, result mutation.Result, passes []pass) (decided mutation.Result, spent int64, ok bool) {
	sel := plan.sel

	for _, stage := range sel.stages(passes) {
		names := sel.names(stage)
		pattern := runPatternOf(names)
		limit := r.selectedLimit(plan, sel.expected(stage))

		run := r.runBinary(PhaseMutants, binaryRun{
			bin:        plan.bin,
			dir:        g.dir,
			args:       append(slices.Clone(r.testBinArgs), pattern),
			active:     plan.rewritten.ActiveLimited(id, loopLimit(sel.total[key])),
			timeout:    limit,
			ownTimeout: r.ownTimeout,
			memory:     plan.memory,
		})
		spent += run.ExecutionTime

		if run.Status == mutation.StatusSurvived {
			continue
		}

		// A run that could not judge says nothing, and neither does one of
		// tests that need those left out of it.
		if run.Status == mutation.StatusError || !r.passTogether(g, plan, pattern, limit) {
			break
		}

		run.Mutant = result.Mutant
		run.Engine = result.Engine
		run.CoveredBy = result.CoveredBy
		run.Functions = result.Functions
		run.ExecutionTime = spent

		if run.Status == mutation.StatusKilled {
			run.KilledBy = killer(names, run.Output)

			if !r.standsAlone(g, plan, run.KilledBy, names) {
				return r.runEverything(g, plan, run, id), spent, true
			}
		}

		r.e.stats.quickFirst.Add(1)

		return run, spent, true
	}

	return mutation.Result{}, spent, false
}

// passTogether reports whether the tests pattern selects pass in one process
// with no mutant on, within the limit they are given with one.
func (r *run) passTogether(g *pkgRun, plan *builtPlan, pattern string, limit time.Duration) bool {
	plan.sel.mu.Lock()

	c := plan.sel.together[pattern]
	if c == nil {
		c = &aloneCheck{}
		plan.sel.together[pattern] = c
	}

	plan.sel.mu.Unlock()

	c.once.Do(func() {
		res := r.runBinary(PhaseAlone, binaryRun{
			bin:        plan.bin,
			dir:        g.dir,
			args:       append(slices.Clone(r.testBinArgs), pattern),
			active:     plan.rewritten.ActiveValue(0),
			timeout:    limit,
			ownTimeout: r.ownTimeout,
			memory:     plan.memory,
		})

		c.ok = res.Status == mutation.StatusSurvived || r.ctx.Err() != nil
	})

	return c.ok
}

// killerFirst runs the test that killed the mutant in an earlier run, alone. It
// returns the mutant's result and true when that test fails again, since one
// failing test is all it takes to kill. In every other case the selected tests
// run as usual, all of them: when the killer survives or times out this time
// they are what decides, in the order the binary has them.
func (r *run) killerFirst(g *pkgRun, plan *builtPlan, id, key int, result mutation.Result, names []string) (mutation.Result, bool) {
	prior := r.e.priorKillers[result.Mutant.ID]
	if prior == "" || len(names) < 2 {
		return mutation.Result{}, false
	}

	sel := plan.sel

	at := slices.Index(names, prior)
	if at < 0 {
		return mutation.Result{}, false
	}

	run := r.runBinary(PhaseMutants, binaryRun{
		bin:        plan.bin,
		dir:        g.dir,
		args:       append(slices.Clone(r.testBinArgs), runPattern(prior)),
		active:     plan.rewritten.ActiveLimited(id, loopLimit(sel.total[key])),
		timeout:    r.selectedLimit(plan, sel.units[sel.passes[key][at].unit].took),
		ownTimeout: r.ownTimeout,
		memory:     plan.memory,
	})

	if run.Status != mutation.StatusKilled {
		return mutation.Result{}, false
	}

	run.Mutant = result.Mutant
	run.Engine = result.Engine
	run.CoveredBy = result.CoveredBy
	run.Functions = result.Functions
	run.KilledBy = prior

	if !r.standsAlone(g, plan, prior, names) {
		return r.runEverything(g, plan, run, id), true
	}

	r.e.stats.killerFirst.Add(1)

	return run, true
}

// standsAlone reports whether a kill by the test killer, or by one of names if
// none is named, holds without a run of every test. A test that failed where all
// were recorded together does not always pass, whatever one run of it says, and
// one that was only recorded together has yet to show that it passes alone.
func (r *run) standsAlone(g *pkgRun, plan *builtPlan, killer string, names []string) bool {
	failed := func(name string) bool { return slices.Contains(plan.sel.failedTogether, name) }
	if failed(killer) || killer == "" && slices.ContainsFunc(names, failed) {
		return false
	}

	return !plan.sel.recordedTogether || r.passAlone(g, plan, killer, names)
}

// passAlone reports whether the test that killed a mutant, or every test that
// might have if none is named, passes when it runs alone and with no mutant on.
// Recording ran the tests together, which does not show that, and a test that
// needs the state of another has failed whatever the mutant did.
func (r *run) passAlone(g *pkgRun, plan *builtPlan, killer string, names []string) bool {
	suspects := names
	if killer != "" {
		suspects = []string{killer}
	}

	for _, name := range suspects {
		plan.sel.mu.Lock()

		c := plan.sel.alone[name]
		if c == nil {
			c = &aloneCheck{}
			plan.sel.alone[name] = c
		}

		plan.sel.mu.Unlock()

		c.once.Do(func() {
			res := r.runBinary(PhaseAlone, binaryRun{
				bin:        plan.bin,
				dir:        g.dir,
				args:       append(slices.Clone(r.testBinArgs), runPattern(name)),
				active:     plan.rewritten.ActiveValue(0),
				timeout:    time.Duration(r.timeout) * time.Second,
				ownTimeout: r.ownTimeout,
			})

			c.ok = res.Status == mutation.StatusSurvived || r.ctx.Err() != nil

			if !c.ok {
				r.e.warnf("Warning: %s does not pass when it runs alone; mutants it kills are run against every test of %s\n", name, g.dir)
			}
		})

		if !c.ok {
			return false
		}
	}

	return true
}

// runEverything runs the mutant against every test of the package, where the
// chosen ones cannot decide it: the test that killed it needs another to pass,
// or one that was not recorded has yet to run. first is the run before it,
// whose time is added.
func (r *run) runEverything(g *pkgRun, plan *builtPlan, first mutation.Result, id int) mutation.Result {
	run := r.runBinary(PhaseMutants, binaryRun{
		bin:        plan.bin,
		dir:        g.dir,
		args:       r.testBinArgs,
		active:     plan.rewritten.ActiveValue(id),
		timeout:    plan.limit,
		ownTimeout: r.ownTimeout,
		memory:     plan.memory,
	})

	run.Mutant = first.Mutant
	run.Engine = first.Engine
	run.CoveredBy = first.CoveredBy
	run.ExecutionTime += first.ExecutionTime
	run.Functions = plan.sel.functionsFor(first.Mutant.Function, nil, true)

	if run.Status == mutation.StatusKilled {
		run.KilledBy = killer(allNames(plan.sel), run.Output)
	}

	return run
}

// allNames returns the names of all tests of sel.
func allNames(sel *selection) []string {
	out := slices.Clone(sel.unrecorded)
	for _, u := range sel.units {
		out = append(out, u.name)
	}

	return out
}

// failedTest matches the line a test binary prints for a top-level test that
// failed, with or without -test.v.
var failedTest = regexp.MustCompile(`(?m)^--- FAIL: (\S+)`)

// killer returns the name of the test that failed in output, which is the
// only one in names if there is only one, and "" if none is named.
func killer(names []string, output string) string {
	if len(names) == 1 {
		return names[0]
	}

	for _, m := range failedTest.FindAllStringSubmatch(output, -1) {
		if slices.Contains(names, m[1]) {
			return m[1]
		}
	}

	return ""
}

// runPatternOf is the -test.run flag that runs the units in names and no other.
func runPatternOf(names []string) string {
	if len(names) == 1 {
		return runPattern(names[0])
	}

	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = regexp.QuoteMeta(n)
	}

	return "-test.run=^(" + strings.Join(quoted, "|") + ")$"
}
