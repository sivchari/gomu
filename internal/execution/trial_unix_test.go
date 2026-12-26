//go:build unix

package execution

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sivchari/gomu/internal/compilecheck"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
	"github.com/sivchari/gomu/internal/workspace"
)

// fakeRun is a package whose test binary is a shell script, so that what the
// first runs decide is seen without building anything.
type fakeRun struct {
	r        *run
	e        *Engine
	g        *pkgRun
	plan     *builtPlan
	log      string
	warnings *strings.Builder
}

// newFakeRun returns a fakeRun of three workers and one switched mutant. The
// script does behavior, shell code that sees the run it is in as $phase
// (baseline, copy, record or list) and the source directory as $src, and passes
// unless that exits.
func newFakeRun(t *testing.T, behavior string) *fakeRun {
	t.Helper()

	dir := sourceModule(t)
	log := filepath.Join(t.TempDir(), "log")

	bin := scriptForParallelTests(t, "src='"+dir+"'\nlog='"+log+"'\n"+`
if [ "$1" = warm ]; then exit 0; fi
case "$*" in
*-test.list=*) phase=list ;;
*)
	if [ -n "$GOMU_RECORD" ]; then
		phase=record
		echo "1 S" >>"${GOMU_RECORD#*:}"
	elif [ "$(pwd -P)" = "$src" ]; then
		phase=baseline
	else
		phase=copy
	fi
	;;
esac
echo "$phase ${GOMU_MEMORY_LIMIT:-0} $(pwd -P)" >>"$log"
`+behavior+`
if [ $phase = list ]; then echo TestA; fi
exit 0`)

	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = e.Close() })

	warnings := &strings.Builder{}
	e.SetWarnWriter(warnings)

	f := &fakeRun{
		e:        e,
		r:        &run{e: e, ctx: context.Background(), timeout: 60, workers: 3, sched: newScheduler()},
		g:        &pkgRun{dir: dir, stageDir: t.TempDir()},
		plan:     &builtPlan{bin: bin, rewritten: &schemata.Plan{Nonce: "n"}},
		log:      log,
		warnings: warnings,
	}
	f.switchMutants(1)

	return f
}

// scriptForParallelTests is script for tests that start processes while others
// write theirs: a process forked while a script is open for writing holds it
// open, and Linux then refuses to run it ("text file busy").
func scriptForParallelTests(t *testing.T, body string) string {
	t.Helper()

	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	return script(t, body)
}

// switchMutants gives the package n mutants, all of them switched.
func (f *fakeRun) switchMutants(n int) {
	f.r.mutants = make([]mutation.Mutant, n)
	f.r.results = make([]mutation.Result, n)
	f.g.members, f.g.done = make([]int, n), make([]bool, n)
	f.plan.ids, f.plan.rewritten.Key = map[int]int{}, map[int]int{}

	for k := range n {
		f.g.members[k] = k
		f.plan.ids[k], f.plan.rewritten.Key[k] = k+1, k+1
	}
}

// processRun is one process of the script.
type processRun struct{ memory, dir string }

// runs returns the processes of the script in phase.
func (f *fakeRun) runs(t *testing.T, phase string) []processRun {
	t.Helper()

	data, err := os.ReadFile(f.log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	var runs []processRun

	for line := range strings.SplitSeq(string(data), "\n") {
		if fields := strings.SplitN(line, " ", 3); len(fields) == 3 && fields[0] == phase {
			runs = append(runs, processRun{memory: fields[1], dir: fields[2]})
		}
	}

	return runs
}

// oneCopy isolates the package the way its first runs leave it: in copies, one
// process at a time.
func (f *fakeRun) oneCopy(t *testing.T) *isolation {
	t.Helper()

	pool, rel, err := f.e.poolFor(f.g.dir)
	if err != nil {
		t.Fatal(err)
	}

	one := &isolation{pool: pool, rel: rel, slots: make(chan struct{}, 1)}
	f.e.setIsolation(f.g.dir, one)

	return one
}

func TestRunTrial_OnlyForFewMutantsAndEnoughWorkers(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		workers, mutants int
		isolated, made   bool
	}{
		"as many workers as runs": {workers: 3, mutants: 1, made: true},
		"more workers than runs":  {workers: 14, mutants: 1, made: true},
		"one worker too few":      {workers: 2, mutants: 1},
		"one worker":              {workers: 1, mutants: 1},
		"no mutant":               {workers: 3, mutants: 0},
		"the most mutants":        {workers: 3, mutants: 32, made: true},
		"one mutant too many":     {workers: 3, mutants: 33},
		"already decided":         {workers: 3, mutants: 1, isolated: true},

		// Two reasons against are no reason for.
		"too few workers, decided": {workers: 2, mutants: 1, isolated: true},
		"no mutant, decided":       {workers: 3, mutants: 0, isolated: true},
		"too many mutants, decided": {
			workers: 3, mutants: 33, isolated: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFakeRun(t, "")
			f.r.workers = tt.workers
			f.switchMutants(tt.mutants)

			if tt.isolated {
				f.e.setIsolation(f.g.dir, &isolation{})
			}

			if _, ok := f.r.runTrial(f.g, f.plan); ok != tt.made {
				t.Errorf("the first runs were made at once: %v, want %v", ok, tt.made)
			}

			if got := len(f.runs(t, "baseline")); (got > 0) != tt.made {
				t.Errorf("%d runs in the source directory", got)
			}
		})
	}
}

// TestRunTrial_NothingRunsWithoutWhatItNeeds checks that the package is left
// undecided, with no process started, when a step before the runs fails.
func TestRunTrial_NothingRunsWithoutWhatItNeeds(t *testing.T) {
	t.Parallel()

	tests := map[string]func(t *testing.T, f *fakeRun){
		"no module": func(t *testing.T, f *fakeRun) {
			f.g.dir = t.TempDir()
		},
		"a source that cannot be read": func(t *testing.T, f *fakeRun) {
			// The copies are there, made while the package was built.
			f.r.selecting = true
			f.r.warmCopies(f.g.dir, 1)

			pool := f.oneCopy(t).pool
			f.e.setIsolation(f.g.dir, nil)
			pool.root = filepath.Join(pool.root, "gone")
		},
		"an interrupted run": func(_ *testing.T, f *fakeRun) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			f.r.ctx = ctx
		},
		"no file for the record": func(_ *testing.T, f *fakeRun) {
			f.g.stageDir = filepath.Join(f.g.stageDir, "gone")
		},
		"no copies": func(t *testing.T, f *fakeRun) {
			pool := f.oneCopy(t).pool
			f.e.setIsolation(f.g.dir, nil)
			pool.err = errors.New("no space left on device")
		},
	}

	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFakeRun(t, "")
			breakIt(t, f)

			if _, ok := f.r.runTrial(f.g, f.plan); ok {
				t.Error("the package was decided about")
			}

			if f.e.isolationOf(f.g.dir) != nil || len(f.runs(t, "baseline"))+len(f.runs(t, "copy")) != 0 {
				t.Error("something ran, or was decided")
			}
		})
	}
}

// TestRunTrial_PassingRunsLeaveOneCheckedCopy checks what the three first runs
// leave behind where they agree. The run in the copy takes long, which the time
// limit has to allow for and the budget must not count.
func TestRunTrial_PassingRunsLeaveOneCheckedCopy(t *testing.T) {
	t.Parallel()

	f := newFakeRun(t, `
case $phase in
baseline) sleep .1; echo '--- PASS: TestA (0.07s)' ;;
copy) sleep 3; : >made ;;
record) : >made ;;
esac`)

	// The system checks a new program the first time it runs, which takes long
	// enough on a loaded macOS to count as the tests'.
	if err := exec.Command(f.plan.bin, "warm").Run(); err != nil {
		t.Fatal(err)
	}

	base, ok := f.r.runTrial(f.g, f.plan)
	if !ok || base.Status != mutation.StatusSurvived {
		t.Fatalf("runTrial() = %s %q, %v", base.Status, base.Error, ok)
	}

	baseline, copied, recorded := f.runs(t, "baseline"), f.runs(t, "copy"), f.runs(t, "record")
	if len(baseline) != 1 || len(copied) != 1 || len(recorded) != 1 {
		t.Fatalf("runs: baseline %v, copy %v, record %v; want one each", baseline, copied, recorded)
	}

	if copied[0].dir == recorded[0].dir || recorded[0].dir == f.g.dir || baseline[0].dir != f.g.dir {
		t.Errorf("the runs share a directory: baseline %s, copy %s, record %s", baseline[0].dir, copied[0].dir, recorded[0].dir)
	}

	if baseline[0].memory == "0" {
		t.Error("the run in the source directory had no bound on memory")
	}

	s := f.e.isolationOf(f.g.dir)
	if s == nil || s.pool == nil || cap(s.slots) != 1 {
		t.Fatalf("isolation = %+v, want one process at a time, in a copy", s)
	}

	// Both copies wrote, were put back, and are there for the mutants.
	if got := f.e.Stats().Restored; got != 2 {
		t.Errorf("%d copies restored, want 2", got)
	}

	if len(s.pool.free) != 2 {
		t.Fatalf("%d copies free, want 2", len(s.pool.free))
	}

	for _, tree := range s.pool.free {
		if !absent(filepath.Join(tree.Dir(), s.rel, "made")) {
			t.Errorf("%s still holds what a run wrote", tree.Dir())
		}
	}

	took := time.Duration(base.ExecutionTime) * time.Millisecond

	// Ten times what the slowest of the passing runs took, which is well above
	// what the run in the source directory alone would give.
	if alone := mutantLimit(took, time.Minute); f.plan.limit < alone+time.Second {
		t.Errorf("limit = %v, want it to allow for the slow run in a copy, not %v", f.plan.limit, alone)
	}

	// Well short of the seconds the copy takes, which reading must not count.
	if f.plan.trial == nil || f.plan.trial.budget < took || f.plan.trial.budget >= took+2*time.Second {
		t.Errorf("trial = %+v, want a budget of the %v the tests take and the little reading the source takes", f.plan.trial, took)
	}

	if f.plan.ran["TestA"] != 70*time.Millisecond {
		t.Errorf("ran = %v", f.plan.ran)
	}

	if _, known := f.e.checked[f.g.dir]; !known {
		t.Error("the tests are not noted to pass")
	}

	if f.plan.sel == nil || len(f.plan.sel.units) != 1 || f.e.Stats().Selected != 1 {
		t.Errorf("sel = %+v, %d selected; want what the recording run said", f.plan.sel, f.e.Stats().Selected)
	}
}

// TestRunTrial_RunsThatDisagreeDecideNothing checks that the package is left to
// be probed, and that what these runs wrote still counts against it then.
func TestRunTrial_RunsThatDisagreeDecideNothing(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"the tests fail":                  `baseline) exit 1 ;;`,
		"the tests run out of time":       `baseline) echo '` + schemata.LoopMessage + `'; exit ` + strconv.Itoa(schemata.LoopExitCode) + ` ;;`,
		"they fail in a copy":             `copy) exit 1 ;;`,
		"they fail in both":               `baseline | copy) exit 1 ;;`,
		"they skip something in the copy": `copy) echo '--- SKIP: TestA (0.00s)' ;;`,
	}

	for name, behavior := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFakeRun(t, `if [ $phase = baseline ]; then : >made; fi
case $phase in `+behavior+` esac`)

			if _, ok := f.r.runTrial(f.g, f.plan); ok {
				t.Fatal("the package was decided about")
			}

			if f.e.isolationOf(f.g.dir) != nil || f.plan.trial != nil || f.plan.limit != 0 {
				t.Errorf("isolation %+v, trial %+v, limit %v; want none", f.e.isolationOf(f.g.dir), f.plan.trial, f.plan.limit)
			}

			before, err := f.e.sourceBefore(f.g.dir, &copyPool{root: filepath.Dir(f.g.dir)})
			if err != nil {
				t.Fatal(err)
			}

			changed, err := before.ChangedFiles()
			if err != nil || !slices.Contains(changed, filepath.Join("p", "made")) {
				t.Errorf("changed since the runs began: %q, %v; want the file they made", changed, err)
			}
		})
	}
}

func TestRunTrial_TestsThatWriteTheSourceRunOneAtATime(t *testing.T) {
	t.Parallel()

	f := newFakeRun(t, `if [ $phase = baseline ]; then : >"$src/made"; fi`)

	if _, ok := f.r.runTrial(f.g, f.plan); ok {
		t.Fatal("the package was left to the one copy")
	}

	if s := f.e.isolationOf(f.g.dir); s == nil || cap(s.slots) != 1 {
		t.Errorf("isolation = %+v, want one process at a time", s)
	}

	if !strings.Contains(f.warnings.String(), "made") {
		t.Errorf("warnings = %q, want the file written", f.warnings)
	}
}

// TestRunTrial_TestsThatWriteWhereTheyRunKeepTheOneCopy has every run write a
// file by a relative path, which the copies do in their copy: what the run in
// the source directory wrote there is then not held against the tests.
func TestRunTrial_TestsThatWriteWhereTheyRunKeepTheOneCopy(t *testing.T) {
	t.Parallel()

	f := newFakeRun(t, `: >out`)

	if _, ok := f.r.runTrial(f.g, f.plan); !ok {
		t.Errorf("the tests were taken to write to the source: %s", f.warnings)
	}
}

// TestRunTrial_UnusableRecordingSelectsNothing checks that a recording run that
// says nothing sure does not choose the tests of the mutants: a mutant it
// wrongly left without a test would not be run at all.
func TestRunTrial_UnusableRecordingSelectsNothing(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"the recording run fails":       `record) exit 1 ;;`,
		"the recording run skips":       `record) echo '--- SKIP: TestA (0.00s)' ;;`,
		"there is no test to list":      `list) exit 0 ;;`,
		"the tests cannot be listed":    `list) exit 1 ;;`,
		"the recording run records not": `record) : >"${GOMU_RECORD#*:}" ;;`,
	}

	for name, behavior := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFakeRun(t, `case $phase in `+behavior+` esac`)

			if _, ok := f.r.runTrial(f.g, f.plan); !ok {
				t.Fatal("the runs that passed were not used")
			}

			if f.plan.sel != nil || f.e.Stats().Selected != 0 {
				t.Errorf("sel = %+v, %d selected; want every test for each mutant", f.plan.sel, f.e.Stats().Selected)
			}
		})
	}
}

func TestAfterTrial_CopiesAreCheckedOnlyForCostlyMutants(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		sel     *selection
		checked bool
	}{
		"cheap":                  {sel: selectionOf(0, time.Millisecond)},
		"costly":                 {sel: selectionOf(0, time.Hour), checked: true},
		"of which nothing known": {checked: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFakeRun(t, "")
			f.oneCopy(t)
			f.plan.sel = tt.sel
			f.plan.trial = &trial{budget: time.Second}

			called := 0

			f.r.afterTrial(f.g, f.plan, mutation.Result{Status: mutation.StatusSurvived}, func(mutation.Result) { called++ })
			f.r.sched.run(1)

			if checked := len(f.runs(t, "copy")) > 0; checked != tt.checked || (f.plan.trial == nil) != tt.checked {
				t.Errorf("copies checked: %v, want %v", checked, tt.checked)
			}

			if called != 1 {
				t.Errorf("the mutants were started %d times", called)
			}
		})
	}
}

// TestCheckCopies_PassingCheckLetsProcessesRunAtOnce checks what the mutants
// are held to after the check: the limit allows for the copies that ran at
// once, and they no longer run one at a time.
func TestCheckCopies_PassingCheckLetsProcessesRunAtOnce(t *testing.T) {
	t.Parallel()

	f := newFakeRun(t, `if [ $phase = copy ]; then sleep .3; fi`)
	f.oneCopy(t)
	f.plan.memory = 123456789
	f.plan.limit = time.Millisecond
	f.plan.trial = &trial{budget: time.Second}

	if base := f.r.checkCopies(f.g, f.plan); base.Status != mutation.StatusSurvived {
		t.Fatalf("base = %s %q", base.Status, base.Error)
	}

	if f.plan.limit < 3*time.Second {
		t.Errorf("limit = %v, want it to allow for the slow copies", f.plan.limit)
	}

	if s := f.e.isolationOf(f.g.dir); s == nil || s.pool == nil || s.slots != nil {
		t.Errorf("isolation = %+v, want copies, several at once", s)
	}

	if f.plan.trial != nil {
		t.Error("the mutants are still to run one at a time")
	}

	if runs := f.runs(t, "baseline"); len(runs) != 1 || runs[0].memory != "123456789" {
		t.Errorf("run in the source directory = %v, want it bounded as the mutants are", runs)
	}
}

func TestCheckCopies_FailingCheckLeavesTheLimit(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"the tests fail":            `exit 1`,
		"the tests run out of time": `echo '` + schemata.LoopMessage + `'; exit ` + strconv.Itoa(schemata.LoopExitCode),
	}

	for name, fail := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFakeRun(t, "case $phase in\nbaseline) "+fail+" ;;\ncopy) sleep .3 ;;\nesac")
			f.oneCopy(t)
			f.plan.limit = time.Millisecond

			f.r.checkCopies(f.g, f.plan)

			if f.plan.limit != time.Millisecond {
				t.Errorf("limit = %v, taken from runs that did not pass", f.plan.limit)
			}
		})
	}
}

// TestWiden_TestsRecordAgainWhereTheFirstRecordingWillNotDo checks when the
// tests are recorded again after the check of copies.
func TestWiden_TestsRecordAgainWhereTheFirstRecordingWillNotDo(t *testing.T) {
	t.Parallel()

	const (
		apart     = ``
		oneByOne  = `if [ $phase = baseline ]; then : >"$src/made"; fi`
		inPlace   = `if [ $phase = copy ]; then exit 1; fi`
		failing   = `if [ $phase = baseline ]; then exit 1; fi`
		timingOut = `if [ $phase = baseline ]; then echo '` + schemata.LoopMessage + `'; exit 87; fi`
	)

	tests := map[string]struct {
		behavior      string
		recorded      bool // by the first recording run
		recordedAgain bool
	}{
		"several at once, recorded":     {behavior: apart, recorded: true},
		"several at once, not recorded": {behavior: apart, recordedAgain: true},
		"one at a time, recorded":       {behavior: oneByOne, recorded: true, recordedAgain: true},
		"one at a time, not recorded":   {behavior: oneByOne, recordedAgain: true},
		"in the source, recorded":       {behavior: inPlace, recorded: true, recordedAgain: true},
		"failing tests":                 {behavior: failing},
		"tests out of time":             {behavior: timingOut},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFakeRun(t, tt.behavior)
			f.oneCopy(t)

			var first *selection
			if tt.recorded {
				first = selectionOf(0, time.Millisecond)
			}

			f.plan.sel = first

			var got []*selection

			f.r.widen(f.g, f.plan, func(mutation.Result) { got = append(got, f.plan.sel) })
			f.r.sched.run(1)

			if len(got) != 1 {
				t.Fatalf("the mutants were started %d times", len(got))
			}

			if again := got[0] != first; again != tt.recordedAgain || (len(f.runs(t, "record")) > 0) != tt.recordedAgain {
				t.Errorf("recorded again: %v, want %v", again, tt.recordedAgain)
			}
		})
	}
}

// TestRunSerially_ChecksCopiesOnceTheMutantsCostMore runs mutants that each
// take a second, on a fake clock, in the one copy.
func TestRunSerially_ChecksCopiesOnceTheMutantsCostMore(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		mutants, cancelAfter int
		budget               time.Duration
		behavior             string
		// ownRunsFor is after how many of the runs a mutant built on its own
		// stops running; zero means none runs, and -1 that it does not stop.
		ownRunsFor      int
		inOrder, queued []int
		checked         bool
	}{
		"beside a mutant built on its own": {mutants: 4, ownRunsFor: -1, inOrder: []int{3, 2, 1, 0}},
		"once none built on its own runs": {
			mutants: 6, ownRunsFor: 3, checked: true,
			inOrder: []int{5, 4, 3}, queued: []int{2, 1, 0},
		},
		// Two seconds spent are not more than the budget of two, and the one
		// mutant left after three is not worth a check.
		"the last one left": {mutants: 4, budget: 2 * time.Second, inOrder: []int{3, 2, 1, 0}},
		"within budget":     {mutants: 3, budget: time.Hour, inOrder: []int{2, 1, 0}},
		"more than one left": {
			mutants: 5, budget: 2 * time.Second, checked: true,
			inOrder: []int{4, 3, 2}, queued: []int{1, 0},
		},
		"no time to spend": {mutants: 3, checked: true, inOrder: []int{2}, queued: []int{1, 0}},
		"interrupted over budget": {
			mutants: 5, budget: 2 * time.Second, cancelAfter: 3,
			inOrder: []int{4, 3, 2},
		},
		"interrupted within budget": {mutants: 5, budget: time.Hour, cancelAfter: 1, inOrder: []int{4}},
		// A check that fails says nothing of how the processes are kept apart.
		"the check fails": {
			mutants: 5, budget: 2 * time.Second, behavior: `if [ $phase = baseline ]; then exit 1; fi`,
			checked: true, inOrder: []int{4, 3, 2, 1, 0},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFakeRun(t, tt.behavior)
			f.switchMutants(tt.mutants)
			// Only the order of the runs follows from this: nothing runs.
			f.plan.noTests = true

			// The later a mutant, the less its tests take.
			took := make([]time.Duration, tt.mutants)
			for k := range took {
				took[k] = time.Duration(tt.mutants-k) * time.Millisecond
			}

			f.plan.sel = selectionOf(0, took...)
			one := f.oneCopy(t)

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				var finished []int

				// As the job of a mutant built on its own holds it while it runs.
				stopOwn := sync.OnceFunc(f.g.checking.RUnlock)
				if tt.ownRunsFor != 0 {
					f.g.checking.RLock()
				}

				f.r.ctx = ctx
				f.r.onResult = func(i int, _ mutation.Result) {
					time.Sleep(time.Second)

					if finished = append(finished, i); len(finished) == tt.cancelAfter {
						cancel()
					}

					if len(finished) == tt.ownRunsFor {
						stopOwn()
					}
				}
				f.plan.trial = &trial{budget: tt.budget}

				released := 0

				f.r.runSerially(f.g, f.plan, func() { released++ })

				if !slices.Equal(finished, tt.inOrder) {
					t.Errorf("run one at a time: %v, want %v", finished, tt.inOrder)
				}

				// A check ends the running one at a time, whatever it finds.
				if checked := f.plan.trial == nil; checked != tt.checked {
					t.Errorf("copies checked: %v, want %v", checked, tt.checked)
				}

				if got := len(f.r.sched.queues[prioRun]); got != len(tt.queued) {
					t.Fatalf("%d queued to run at once, want %d", got, len(tt.queued))
				}

				if len(tt.queued) == 0 && tt.cancelAfter == 0 && f.e.isolationOf(f.g.dir) != one {
					t.Errorf("isolation = %+v, want the one copy", f.e.isolationOf(f.g.dir))
				}

				finished = nil

				f.r.sched.run(1)

				// The scheduler starts what takes longest first.
				slices.Sort(finished)
				slices.Reverse(finished)

				if !slices.Equal(finished, tt.queued) {
					t.Errorf("run from the queue: %v, want %v", finished, tt.queued)
				}

				if tt.cancelAfter == 0 && released != tt.mutants {
					t.Errorf("released %d of %d", released, tt.mutants)
				}
			})
		})
	}
}

// TestDispatch_MutantsBuiltOnTheirOwnWaitForTheCheckOfCopies has a mutant of
// the package that is built on its own start while copies are checked. How the
// processes are kept apart is not decided then, and its tests would run in the
// source directory, beside those of the check.
func TestDispatch_MutantsBuiltOnTheirOwnWaitForTheCheckOfCopies(t *testing.T) {
	log := filepath.Join(t.TempDir(), "ran_in")

	_, mutants := module(t, map[string]string{
		"a.go": "package m\n\nfunc Add(a, b int) int { return a + b }\n",
		"a_test.go": `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	dir, _ := os.Getwd()
	if err := os.WriteFile(` + strconv.Quote(log) + `, []byte(dir), 0o600); err != nil {
		t.Fatal(err)
	}
	if Add(1, 2) != 3 {
		t.Fatal("wrong")
	}
}
`,
	}, "a.go")

	tests := map[string]string{
		"a check that decides":         "",
		"a check that decides nothing": `if [ $phase = baseline ]; then exit 1; fi`,
	}

	for name, behavior := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFakeRun(t, behavior)
			f.g.dir = filepath.Dir(mutants[0].FilePath)

			// Three mutants switched in, which the script stands for, and one
			// built on its own.
			f.switchMutants(4)
			delete(f.plan.ids, 3)
			f.r.mutants[3] = mutants[0]
			f.g.verdicts = make([]compilecheck.Result, 4)
			f.g.verdicts[3].Verdict = compilecheck.Compiles
			f.g.goLimit = time.Minute
			f.plan.rewritten.Fallback = map[int]string{3: "not switchable"}
			f.plan.trial = &trial{}

			// The check is under way, and held there, once it makes its second
			// copy.
			var copies atomic.Int64

			checking, release := make(chan struct{}), make(chan struct{})
			f.oneCopy(t).pool.copy = func(src, dir, skip string) (*workspace.Tree, error) {
				if copies.Add(1) == 2 {
					close(checking)
					<-release
				}

				return workspace.Copy(src, dir, skip)
			}

			f.r.dispatch(f.g, f.plan, "", []int{0, 1, 2, 3}, nil, map[int]string{})

			// As two workers would take them: the one built on its own is
			// expected to take longest, so it is first.
			own, _ := f.r.sched.next()
			serial, _ := f.r.sched.next()

			var wg sync.WaitGroup

			wg.Go(serial)
			<-checking

			done := make(chan struct{})

			wg.Go(func() {
				defer close(done)

				own()
			})

			for !closed(done) && !waitsToRead() {
				time.Sleep(time.Millisecond)
			}

			close(release)
			wg.Wait()
			f.r.sched.release()
			f.r.sched.release()
			f.r.sched.run(1)

			ranIn, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("the tests of the mutant built on its own did not run: %v, %+v", err, f.r.results[3])
			}

			if string(ranIn) == f.g.dir {
				t.Errorf("the tests of the mutant built on its own ran in the source directory %s", ranIn)
			}
		})
	}
}

// closed reports whether c is closed.
func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// waitsToRead reports whether a goroutine of dispatch waits for a lock to read,
// which its stack says where nothing else would without a time to wait.
func waitsToRead() bool {
	buf := make([]byte, 1<<20)

	for stack := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(stack, "sync.(*RWMutex).RLock(") && strings.Contains(stack, "(*run).dispatch.") {
			return true
		}
	}

	return false
}
