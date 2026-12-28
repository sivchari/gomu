package gomu

import (
	"strings"
	"testing"
)

// TestRun_TimingListsWhatAReusedRunDoes checks that the time of a run that
// reuses every verdict is accounted for: it still runs the tests.
func TestRun_TimingListsWhatAReusedRunDoes(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	setupChangedLinesRun(t, "return x + 2")

	// With -count the tests run again although nothing changed.
	opts := &RunOptions{
		Workers: 1, Timeout: 60, Incremental: true, ChangedLines: true, BaseSHA: "HEAD~1", Verbose: true,
		TestArgs: []string{"-count=1"},
	}

	if _, err := runChangedLinesEngine(t, opts); err != nil {
		t.Fatal(err)
	}

	out, err := runChangedLinesEngine(t, opts)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out, "Reused ") {
		t.Fatalf("the second run reused nothing:\n%s", out)
	}

	_, table, ok := strings.Cut(out, "Timing (")
	if !ok {
		t.Fatalf("no timing table:\n%s", out)
	}

	for _, phase := range []string{"load", "diff", "list inputs", "generate", "plan reuse", "original tests"} {
		if !strings.Contains(table, "\n  "+phase+" ") {
			t.Errorf("the timing table does not list %q:\n%s", phase, table)
		}
	}
}
