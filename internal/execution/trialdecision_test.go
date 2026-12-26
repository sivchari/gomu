package execution

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
	"github.com/sivchari/gomu/internal/workspace"
)

// selectionOf returns a selection in which the test that runs the mutant k
// takes took[k], and no test runs it where that is negative.
func selectionOf(startup time.Duration, took ...time.Duration) *selection {
	s := &selection{startup: startup, recordedTogether: true, passes: map[int][]pass{}}

	for k, d := range took {
		if d >= 0 {
			s.passes[k+1] = []pass{{unit: len(s.units)}}
			s.units = append(s.units, unit{name: "Test" + strconv.Itoa(k), took: d})
		}
	}

	return s
}

// TestCheap_OneAtATimeUpToThreeChecksOfCopies has a check of copies take ten
// seconds and each process of the tests one before its first test.
func TestCheap_OneAtATimeUpToThreeChecksOfCopies(t *testing.T) {
	t.Parallel()

	const (
		budget  = 10 * time.Second
		startup = time.Second
		// asCheck is a test with which a mutant takes as long as the check.
		asCheck = budget - startup
		none    = time.Duration(-1)
	)

	tests := map[string]struct {
		took []time.Duration // by mutant, see selectionOf
		done []int
		// alone are the mutants that are built on their own.
		alone    []int
		releases bool
		want     bool
	}{
		"no mutant":                     {want: true},
		"one as long as the check":      {took: []time.Duration{asCheck}, want: true},
		"one longer than the check":     {took: []time.Duration{asCheck + time.Millisecond}},
		"two as long as the check":      {took: []time.Duration{asCheck, asCheck}, want: true},
		"three checks in all":           {took: []time.Duration{asCheck, asCheck, asCheck}, want: true},
		"more than three checks in all": {took: []time.Duration{asCheck, asCheck, asCheck, 0}},
		"mutants no test runs":          {took: slices.Repeat([]time.Duration{none}, 100), want: true},
		"a done mutant":                 {took: []time.Duration{time.Hour, asCheck}, done: []int{0}, want: true},
		"a costly one after a done one": {took: []time.Duration{0, time.Hour}, done: []int{0}},
		"one built on its own":          {took: []time.Duration{0, 0}, alone: []int{1}},
		"a done one built on its own":   {took: []time.Duration{0, 0}, alone: []int{1}, done: []int{1}, want: true},
		"one likely to run to the end":  {took: []time.Duration{0}, releases: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := len(tt.took)
			r := &run{mutants: make([]mutation.Mutant, n)}
			g := &pkgRun{members: make([]int, n), done: make([]bool, n)}
			plan := &builtPlan{
				ids:       map[int]int{},
				rewritten: &schemata.Plan{Key: map[int]int{}},
				sel:       selectionOf(startup, tt.took...),
				limit:     time.Hour,
				trial:     &trial{budget: budget},
			}

			for k := range n {
				g.members[k] = k
				plan.ids[k], plan.rewritten.Key[k] = k+1, k+1
			}

			for _, k := range tt.done {
				g.done[k] = true
			}

			for _, k := range tt.alone {
				delete(plan.ids, k)
			}

			if tt.releases {
				r.mutants[0] = mutation.Mutant{Original: "mu.Unlock()"}
			}

			if got := r.cheap(g, plan); got != tt.want {
				t.Errorf("cheap() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUnmutatedRun_RunsEveryTestWithinTheTimeoutOfTheRun(t *testing.T) {
	t.Parallel()

	args := make([]string, 1, 2)
	args[0] = "-test.short"

	r := &run{timeout: 60, testBinArgs: args, ownTimeout: true}
	got := r.unmutatedRun(&pkgRun{dir: "dir"}, &builtPlan{bin: "bin", rewritten: &schemata.Plan{Nonce: "n"}})

	if got.timeout != time.Minute || !got.ownTimeout {
		t.Errorf("timeout = %v, own %v; want the 60 seconds of the run", got.timeout, got.ownTimeout)
	}

	if !slices.Equal(got.args, []string{"-test.short", "-test.v"}) || got.bin != "bin" || got.dir != "dir" || got.active != "n:0" {
		t.Errorf("run = %+v", got)
	}

	// The arguments of the mutants' runs are not to grow one.
	if args[:2][1] != "" {
		t.Error("the flags of the run were written to")
	}
}

func TestPassed_MutantsAreJudgedByThePassingRun(t *testing.T) {
	t.Parallel()

	base := mutation.Result{ExecutionTime: 500, Output: "--- PASS: TestA (0.25s)\n"}

	tests := map[string]struct {
		copied, limit, want time.Duration
	}{
		"the run in the source":  {want: 5 * time.Second},
		"a slower run in a copy": {copied: 700 * time.Millisecond, want: 7 * time.Second},
		"a slower earlier run":   {limit: 9 * time.Second, want: 9 * time.Second},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			e, err := New()
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = e.Close() })

			e.memory.Store("dir", int64(1<<31))

			r := &run{e: e, timeout: 60}
			plan := &builtPlan{limit: tt.limit}

			r.passed(&pkgRun{dir: "dir"}, plan, base, tt.copied)

			if plan.limit != tt.want {
				t.Errorf("limit = %v, want %v", plan.limit, tt.want)
			}

			if plan.memory != 1<<31 || plan.ran["TestA"] != 250*time.Millisecond {
				t.Errorf("memory %d, ran %v", plan.memory, plan.ran)
			}

			if failure, known := e.checked["dir"]; !known || failure != nil {
				t.Error("the tests are not noted to pass")
			}
		})
	}
}

func TestWarmCopies_CopiesAheadOnlyForTheFirstRuns(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		selecting        bool
		workers, mutants int
		isolated         bool
		copies           int
	}{
		"as many workers as runs": {selecting: true, workers: 3, mutants: 1, copies: 2},
		"more workers than runs":  {selecting: true, workers: 14, mutants: 1, copies: 2},
		"one worker too few":      {selecting: true, workers: 2, mutants: 1},
		"one worker":              {selecting: true, workers: 1, mutants: 1},
		"no mutant":               {selecting: true, workers: 3},
		"the most mutants":        {selecting: true, workers: 3, mutants: 32, copies: 2},
		"one mutant too many":     {selecting: true, workers: 3, mutants: 33},
		"every test for each":     {workers: 3, mutants: 1},
		"already decided":         {selecting: true, workers: 3, mutants: 1, isolated: true},

		// Two reasons against are no reason for.
		"every test, too few workers":     {workers: 2, mutants: 1},
		"too few workers, no mutant":      {selecting: true, workers: 2},
		"too few workers, too many":       {selecting: true, workers: 2, mutants: 33},
		"too many mutants, already known": {selecting: true, workers: 3, mutants: 33, isolated: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := sourceModule(t)

			e, err := New()
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = e.Close() })

			if tt.isolated {
				e.setIsolation(dir, &isolation{})
			}

			r := &run{e: e, selecting: tt.selecting, workers: tt.workers}
			r.warmCopies(dir, tt.mutants)

			pool, _, err := e.poolFor(dir)
			if err != nil {
				t.Fatal(err)
			}

			if len(pool.free) != tt.copies {
				t.Errorf("%d copies made ahead, want %d", len(pool.free), tt.copies)
			}

			// The first runs take what was made ahead.
			if tt.copies > 0 {
				if _, ok := pool.takeBoth(); !ok || pool.made != tt.copies {
					t.Errorf("%d copies made once the first runs have theirs, want %d", pool.made, tt.copies)
				}
			}
		})
	}
}

// TestWarmCopies_FailureLeavesNothing checks that copies that cannot be made
// are left to the runs that need them to report.
func TestWarmCopies_FailureLeavesNothing(t *testing.T) {
	t.Parallel()

	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = e.Close() })

	r := &run{e: e, selecting: true, workers: 3}

	// No module to copy.
	r.warmCopies(t.TempDir(), 1)

	dir := sourceModule(t)

	pool, _, err := e.poolFor(dir)
	if err != nil {
		t.Fatal(err)
	}

	pool.copy = func(_, _, _ string) (*workspace.Tree, error) { return nil, errors.New("no space left on device") }

	r.warmCopies(dir, 1)

	if len(pool.free) != 0 {
		t.Errorf("free = %v, want none", pool.free)
	}
}

func TestTakeBoth_GivesBackTheFirstWhenTheSecondFails(t *testing.T) {
	t.Parallel()

	made := 0
	pool := &copyPool{root: filepath.Dir(sourceModule(t)), base: t.TempDir(), copy: func(src, dir, skip string) (*workspace.Tree, error) {
		if made++; made > 1 {
			return nil, errors.New("no space left on device")
		}

		return workspace.Copy(src, dir, skip)
	}}

	if _, ok := pool.takeBoth(); ok {
		t.Error("two copies were taken although only one can be made")
	}

	if len(pool.free) != 1 {
		t.Errorf("%d copies free, want the first one back", len(pool.free))
	}
}
