package gomu

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// TestRun_InterruptKeepsTheDecidedVerdicts cancels a run after its first
// verdicts, in the middle of a package: those are kept, no mutant that was
// still open is stored, and the next run runs only the rest.
func TestRun_InterruptKeepsTheDecidedVerdicts(t *testing.T) {
	project := libProject(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	decided := make(map[string]mutation.Status)

	interrupted := runProjectContext(ctx, t, project, &RunOptions{Workers: 1}, func(e *Engine) {
		e.afterVerdict = func(r mutation.Result) {
			decided[r.Mutant.ID] = r.Status

			if len(decided) == 2 {
				cancel()
			}
		}
	})

	if interrupted.err == nil {
		t.Fatal("the cancelled run did not fail")
	}

	if want := "2 of "; !strings.Contains(interrupted.err.Error(), want) {
		t.Errorf("the error does not say how many verdicts are stored: %v", interrupted.err)
	}

	store, err := results.Open(project + "/.gomu/results.json")
	if err != nil {
		t.Fatal(err)
	}

	entries := store.Entries()
	if len(entries) != len(decided) {
		t.Errorf("%d entries stored, %d verdicts were decided", len(entries), len(decided))
	}

	for _, e := range entries {
		if e.Status != decided[e.ID] {
			t.Errorf("mutant %s is stored as %s, decided as %q", e.ID, e.Status, decided[e.ID])
		}
	}

	resumed := runProject(t, project, &RunOptions{})
	requireOK(t, resumed)

	if got := resumed.summary.ReusedMutants; got != len(decided) {
		t.Errorf("the resumed run reused %d verdicts, want %d\n%s", got, len(decided), resumed.output)
	}

	if resumed.executed() == 0 {
		t.Error("the resumed run executed nothing: no mutant was open when the run was cancelled")
	}
}

// TestRun_MutantKilledFromOutsideRunsAgain checks that a test process that
// ends by SIGKILL decides nothing: the mutant is an error that is not stored.
func TestRun_MutantKilledFromOutsideRunsAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no signals")
	}

	project := libProject(t)
	// Neg has a mutant that does get a verdict: a run that gets none fails.
	writeProjectFile(t, project, "lib/neg.go", "package lib\n\nfunc Neg(x int) int {\n\treturn -x\n}\n")
	writeProjectFile(t, project, "lib/lib_test.go", `package lib

import (
	"os"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		p, _ := os.FindProcess(os.Getpid())
		_ = p.Kill()
		time.Sleep(time.Minute)
	}
}

func TestNeg(t *testing.T) {
	if Neg(4) != -4 {
		t.Fatal("Neg(4)")
	}
}
`)

	for _, run := range []string{"first", "second"} {
		r := runProject(t, project, &RunOptions{})
		requireOK(t, r)

		errors := 0

		for _, res := range r.summary.Results {
			if res.Status != mutation.StatusError {
				continue
			}

			errors++

			if res.Reused {
				t.Errorf("%s run: %s is reused", run, res.Mutant.ID)
			}
		}

		if errors == 0 {
			t.Errorf("%s run: no mutant is an error\n%s", run, r.output)
		}
	}
}
