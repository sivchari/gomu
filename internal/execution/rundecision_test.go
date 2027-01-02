package execution

import (
	"slices"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

func TestUnmutatedRun_RunsEveryTestWithinTheTimeoutOfTheRun(t *testing.T) {
	t.Parallel()

	args := make([]string, 1, 2)
	args[0] = "-test.short"

	r := &run{timeout: 60, testBinArgs: args}
	got := r.unmutatedRun(&pkgRun{dir: "dir"}, &builtPlan{bin: "bin", rewritten: &schemata.Plan{Nonce: "n"}})

	if got.timeout != time.Minute {
		t.Errorf("timeout = %v; want the 60 seconds of the run", got.timeout)
	}

	if !slices.Equal(got.args, args) || got.bin != "bin" || got.dir != "dir" || got.active != "n:0" {
		t.Errorf("run = %+v", got)
	}

	// The arguments of the mutants' runs are not to grow one.
	if args[:2][1] != "" {
		t.Error("the flags of the run were written to")
	}
}

func TestPassed_MutantsAreJudgedByThePassingRun(t *testing.T) {
	t.Parallel()

	base := mutation.Result{ExecutionTime: 500}

	tests := map[string]struct {
		pool                *copyPool
		copied, limit, want time.Duration
	}{
		"the run in the source":        {want: 5 * time.Second},
		"a slower run in a copy":       {pool: &copyPool{}, copied: 700 * time.Millisecond, want: 7 * time.Second},
		"a faster run in a copy":       {pool: &copyPool{}, copied: 300 * time.Millisecond, want: 3 * time.Second},
		"a copy under one millisecond": {pool: &copyPool{}, want: 2 * time.Second},
		"a slower earlier run":         {limit: 9 * time.Second, want: 9 * time.Second},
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
			e.setIsolation("dir", &isolation{pool: tt.pool})

			r := &run{e: e, timeout: 60}
			plan := &builtPlan{limit: tt.limit}

			r.passed(&pkgRun{dir: "dir"}, plan, base, tt.copied)

			if plan.limit != tt.want {
				t.Errorf("limit = %v, want %v", plan.limit, tt.want)
			}

			if plan.memory != 1<<31 {
				t.Errorf("memory %d, want %d", plan.memory, 1<<31)
			}

			if failure, known := e.checked["dir"]; !known || failure != nil {
				t.Error("the tests are not noted to pass")
			}
		})
	}
}
