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
		sel:       selectionOf(0, time.Second, -1, 2*time.Second),
	}

	want := []switched{{i: 0, id: 1, key: 1, cost: 1000}, {i: 2, id: 3, key: 3, cost: 2000}}
	if got := r.switched(g, plan); !slices.Equal(got, want) {
		t.Errorf("switched() = %+v, want %+v", got, want)
	}
}
