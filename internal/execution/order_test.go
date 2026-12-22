package execution

import (
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestSelection_ExpectedIsTheTestsTimesAndTheLongestStart(t *testing.T) {
	t.Parallel()

	sel := &selection{
		units: []unit{{"TestA", 40 * time.Millisecond}, {"TestB", 300 * time.Millisecond}, {"TestC", 60 * time.Millisecond}},
		ran:   map[string]time.Duration{"TestA": 0, "TestB": 200 * time.Millisecond, "TestC": 10 * time.Millisecond},
	}
	passes := []pass{{unit: 0}, {unit: 1}, {unit: 2}}

	// 300ms alone, 210ms of tests and 5ms of rounding for each.
	if got, want := sel.expected(passes), 525*time.Millisecond; got != want {
		t.Errorf("expected = %v, want %v", got, want)
	}

	// A test the baseline did not time: what each took alone.
	delete(sel.ran, "TestC")

	if got, want := sel.expected(passes), 400*time.Millisecond; got != want {
		t.Errorf("with a test of unknown time, expected = %v, want %v", got, want)
	}

	sel.recordedTogether = true

	if got, want := sel.expected(passes[:1]), 40*time.Millisecond; got != want {
		t.Errorf("recorded together, expected = %v, want %v", got, want)
	}
}

func TestReleases_IsCodeOthersWaitFor(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		original, mutated string
		want              bool
	}{
		{"defer mu.RUnlock()", "", true},
		{"wg.Done()", "", true},
		{"close(done)", "", true},
		{"{\n\t<-ready\n}", "{}", true},
		{"enclose(x)", "", false},
		{"n++", "", false},
		{"mu.Unlock()", "mu.Unlock()", false},
		{"\"Unlock()\"", "\"\"", false},
	} {
		if got := releases(mutation.Mutant{Original: tt.original, Mutated: tt.mutated}); got != tt.want {
			t.Errorf("releases(%q -> %q) = %v, want %v", tt.original, tt.mutated, got, tt.want)
		}
	}
}
