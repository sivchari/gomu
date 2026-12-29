package gomu

import (
	"errors"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestRun_FailedBaselineDoesNotJudgeOrStoreMutants(t *testing.T) {
	project, _ := aloneProject(t, `
func Size() int {
	const n = 2 * 3

	return n
}
`)

	// Size needs individual builds, which run against the original baseline.
	writeProjectFile(t, project, "size_test.go", `package calc

import (
	"os"
	"testing"
)

func TestSize(t *testing.T) {
	if Size() != 6 {
		t.Fatal("Size")
	}
}

func TestOriginalBaseline(t *testing.T) {
	if os.Getenv("GOMU_ACTIVE") == "" && os.Getenv("GOMU_RECORD") == "" {
		t.Fatal("original baseline failed")
	}
}
`)

	requireFailure := func(r reuseRun) {
		t.Helper()

		if !errors.Is(r.err, ErrTestsDoNotPass) || !strings.Contains(r.output, "TestOriginalBaseline") {
			t.Fatalf("run: %v\n%s", r.err, r.output)
		}

		if len(r.summary.Results) == 0 {
			t.Fatal("no mutants were reported")
		}

		for _, res := range r.summary.Results {
			if res.Status != mutation.StatusError || res.Reused {
				t.Errorf("mutant %s: %s, reused %v", res.Mutant.ID, res.Status, res.Reused)
			}
		}
	}

	requireFailure(runProject(t, project, &RunOptions{}))

	if entries := storedEntries(t, project); len(entries) != 0 {
		t.Errorf("failed package left %d stored verdicts", len(entries))
	}

	requireOK(t, runProject(t, project, &RunOptions{TestArgs: []string{"-skip", "^TestOriginalBaseline$"}}))
	requireFailure(runProject(t, project, &RunOptions{}))
}
