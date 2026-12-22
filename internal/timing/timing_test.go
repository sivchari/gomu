package timing

import (
	"strings"
	"testing"
)

func TestSum_CountsOverlappingTimeOnce(t *testing.T) {
	t.Parallel()

	got := sum("x", []span{{4, 6}, {0, 3}, {1, 2}, {2, 4}, {8, 9}})
	want := phase{name: "x", n: 5, busy: 9, wall: 7, from: 0, to: 9, longest: 3}

	if got != want {
		t.Errorf("sum = %+v, want %+v", got, want)
	}
}

func TestLastFull_IsTheLastMomentEveryWorkerHadAJob(t *testing.T) {
	t.Parallel()

	spans := []span{{0, 4}, {1, 3}, {3, 5}, {6, 9}}

	if got := lastFull(spans, 2); got != 4 {
		t.Errorf("lastFull = %v, want 4", got)
	}

	if got := lastFull(spans, 3); got != 0 {
		t.Errorf("lastFull with never that many = %v, want the start", got)
	}
}

func TestRecorder_WritesEveryPhaseAndTheIdleTime(t *testing.T) {
	t.Parallel()

	r := New()
	r.Start("build")()
	r.Start(Job)()

	var out strings.Builder

	r.Write(&out, 2)

	for _, want := range []string{"2 workers", "build", "workers idle:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q is missing in:\n%s", want, out.String())
		}
	}

	if strings.Contains(out.String(), "\n  "+Job) {
		t.Errorf("the jobs are listed as a phase:\n%s", out.String())
	}
}

func TestRecorder_NilRecordsNothing(t *testing.T) {
	t.Parallel()

	var r *Recorder

	r.Start("build")()

	var out strings.Builder

	r.Write(&out, 1)

	if out.Len() != 0 {
		t.Errorf("a nil recorder wrote %q", out.String())
	}
}
