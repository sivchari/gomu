package execution

import (
	"slices"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

func TestSwitched_ListsTheSwitchedMembersWithWhatTheirTestsTake(t *testing.T) {
	t.Parallel()

	r := &run{e: &Engine{}, mutants: make([]mutation.Mutant, 3)}
	g := &pkgRun{members: []int{0, 1, 2}}
	plan := &builtPlan{
		// The second mutant is built on its own.
		ids:       map[int]int{0: 1, 2: 3},
		rewritten: &schemata.Plan{Key: map[int]int{0: 1, 2: 3}},
		sel: &selection{
			units:            []unit{{"TestA", time.Second}, {"TestB", 2 * time.Second}},
			passes:           map[int][]pass{1: {{unit: 0}}, 3: {{unit: 1}}},
			recordedTogether: true,
		},
	}

	want := []switched{{i: 0, id: 1, key: 1, cost: 1000}, {i: 2, id: 3, key: 3, cost: 2000}}
	if got := r.switched(g, plan); !slices.Equal(got, want) {
		t.Errorf("switched() = %+v, want %+v", got, want)
	}
}

func TestUnmutatedRun_RunsEveryTestWithinTheTimeoutOfTheRun(t *testing.T) {
	t.Parallel()

	args := make([]string, 1, 2)
	args[0] = "-test.short"

	r := &run{timeout: 60, testBinArgs: args}
	got := r.unmutatedRun(&pkgRun{dir: "dir"}, &builtPlan{bin: "bin", rewritten: &schemata.Plan{Nonce: "n"}})

	if got.timeout != time.Minute {
		t.Errorf("timeout = %v; want the 60 seconds of the run", got.timeout)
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
