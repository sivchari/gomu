package execution

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

func TestComparesValues_OnlyWhereTheRunsRepeat(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = e.Close() })

	interrupted, cancel := context.WithCancel(context.Background())
	cancel()

	tests := map[string]struct {
		goflags string
		args    []string
		// interrupted stands for a go command that cannot be asked for GOFLAGS.
		interrupted bool
		want        bool
	}{
		"no flag":                      {want: true},
		"a flag of no matter":          {goflags: "-tags=x", want: true},
		"the race detector":            {args: []string{"-race"}},
		"shuffled":                     {args: []string{"-shuffle=on"}},
		"both":                         {args: []string{"-race", "-shuffle=on"}},
		"the race detector by GOFLAGS": {goflags: "-race"},
		"a quoted flag in GOFLAGS":     {goflags: "'-race'"},
		"shuffled by GOFLAGS":          {goflags: "-shuffle=on"},
		"unknown GOFLAGS":              {interrupted: true},
		"unknown GOFLAGS, raced":       {interrupted: true, args: []string{"-race"}},
		"unknown GOFLAGS, shuffled":    {interrupted: true, args: []string{"-shuffle=on"}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GOFLAGS", tt.goflags)
			e.SetTestArgs(tt.args)

			ctx := context.Background()
			if tt.interrupted {
				ctx = interrupted
			}

			if got := e.comparesValues(ctx); got != tt.want {
				t.Errorf("comparesValues() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSwitched_AMutantThatNeedsNoRunCostsNothing(t *testing.T) {
	t.Parallel()

	r := &run{e: &Engine{}, mutants: make([]mutation.Mutant, 3)}
	g := &pkgRun{members: []int{0, 1, 2}}
	plan := &builtPlan{
		// The second mutant is built on its own.
		ids:       map[int]int{0: 1, 2: 3},
		rewritten: &schemata.Plan{Key: map[int]int{0: 1, 2: 3}},
		sel:       selectionOf(0, time.Second, -1, time.Second),
		unchanged: map[int]bool{3: true},
	}

	want := []switched{{i: 0, id: 1, key: 1, cost: 1000}, {i: 2, id: 3, key: 3}}
	if got := r.switched(g, plan); !slices.Equal(got, want) {
		t.Errorf("switched() = %+v, want %+v", got, want)
	}
}

func TestUnchanged_AnEarlierKillOutweighsTheRecording(t *testing.T) {
	t.Parallel()

	r := &run{
		e:       &Engine{priorKillers: map[string]string{"killed before": storedKiller}},
		mutants: []mutation.Mutant{{ID: "new"}, {ID: "killed before"}},
	}
	// The mutant with the ID 1 never differed.
	plan := &builtPlan{unchanged: map[int]bool{1: true}}

	for _, tt := range []struct {
		i, id int
		want  bool
	}{
		{i: 0, id: 1, want: true},
		{i: 1, id: 1},
		{i: 0, id: 2},
		{i: 1, id: 2},
	} {
		if got := r.unchanged(plan, tt.i, tt.id); got != tt.want {
			t.Errorf("unchanged(%q, id %d) = %v, want %v", r.mutants[tt.i].ID, tt.id, got, tt.want)
		}
	}
}

// TestRecordAllRun_GoesToTheEndOnlyForValuesStillToCompare checks when the
// recording run may stop at the first site that no test can be named for.
func TestRecordAllRun_GoesToTheEndOnlyForValuesStillToCompare(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		compared, unchanged map[int]bool
		toTheEnd            bool
	}{
		"nothing compared":              {},
		"nothing compared, run before":  {unchanged: map[int]bool{}},
		"values still to compare":       {compared: map[int]bool{1: true}, toTheEnd: true},
		"values compared by a run over": {compared: map[int]bool{1: true}, unchanged: map[int]bool{}},
	}

	for name, tt := range tests {
		rewritten := &schemata.Plan{Nonce: "n", Compared: tt.compared}
		rc := &recorder{r: &run{}, g: &pkgRun{}, plan: &builtPlan{rewritten: rewritten, unchanged: tt.unchanged}}

		want := rewritten.RecordStopValue("file")
		if tt.toTheEnd {
			want = rewritten.RecordValue("file")
		}

		if got := rc.recordAllRun("file").record; got != want {
			t.Errorf("%s: record = %q, want %q", name, got, want)
		}
	}
}

func TestNoteUnchanged_OnlyAPassingRunSaysWhatNeverDiffers(t *testing.T) {
	t.Parallel()

	// record writes the record of a run in which the mutant id differed.
	record := func(t *testing.T, id string) string {
		t.Helper()

		file := filepath.Join(t.TempDir(), "record")
		if err := os.WriteFile(file, []byte("7 S\n7 D "+id+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		return file
	}

	newPlan := func() *builtPlan {
		return &builtPlan{rewritten: &schemata.Plan{Compared: map[int]bool{1: true, 2: true, 3: true}}}
	}

	passed := mutation.Result{Status: mutation.StatusSurvived}

	plan := newPlan()
	plan.noteUnchanged(record(t, "2"), passed)

	if want := map[int]bool{1: true, 3: true}; !maps.Equal(plan.unchanged, want) {
		t.Errorf("unchanged = %v, want %v", plan.unchanged, want)
	}

	// A later run takes out more and puts nothing back.
	plan.noteUnchanged(record(t, "1"), passed)

	if want := map[int]bool{3: true}; !maps.Equal(plan.unchanged, want) {
		t.Errorf("after a second run unchanged = %v, want %v", plan.unchanged, want)
	}

	for name, tt := range map[string]struct {
		status mutation.Status
		file   string
	}{
		"a failing run":   {status: mutation.StatusKilled, file: record(t, "2")},
		"a run cut short": {status: mutation.StatusTimedOut, file: record(t, "2")},
		"no record":       {status: mutation.StatusSurvived, file: filepath.Join(t.TempDir(), "gone")},
	} {
		plan := newPlan()
		plan.noteUnchanged(tt.file, mutation.Result{Status: tt.status})

		if plan.unchanged != nil {
			t.Errorf("%s: unchanged = %v, want nothing known", name, plan.unchanged)
		}
	}
}
