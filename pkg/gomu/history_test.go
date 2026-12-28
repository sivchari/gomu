package gomu

import "testing"

// TestRun_AKillerOfAnEarlierRunDoesNotDecideWhetherAMutantRuns checks that the
// run after one that saw a mutant killed says of it what a run with no stored
// results says.
func TestRun_AKillerOfAnEarlierRunDoesNotDecideWhetherAMutantRuns(t *testing.T) {
	project, _ := aloneProject(t, "")

	writeProjectFile(t, project, "calc.go", `package calc

var factor = 2

func Scale(x int) int { return x * factor }
`)

	// TestB kills the mutant that adds instead of multiplying.
	writeProjectFile(t, project, "calc_test.go", `package calc

import "testing"

func TestA(t *testing.T) { Scale(2) }

func TestReset(t *testing.T) { factor = 2 }

func TestB(t *testing.T) {
	if Scale(3) != 6 {
		t.Fatal("Scale")
	}
}
`)

	requireOK(t, runProject(t, project, &RunOptions{}))

	id := ""

	for _, entry := range storedEntries(t, project) {
		if entry.Mutated == "+" && entry.KilledBy == "TestB" {
			id = entry.ID
		}
	}

	if id == "" {
		t.Fatal("the first run stored no kill by TestB")
	}

	// Now factor is 2 wherever all tests together look at it, where 2*2 and 2+2
	// are the same, and 3 after TestA alone.
	writeProjectFile(t, project, "calc_test.go", `package calc

import "testing"

func TestA(t *testing.T) {
	Scale(2)
	factor = 3
}

func TestReset(t *testing.T) { factor = 2 }

func TestB(t *testing.T) {
	if Scale(2) != 2*factor {
		t.Fatal("Scale")
	}
}
`)

	status := func(opts *RunOptions) string {
		requireOK(t, runProject(t, project, opts))

		for _, entry := range storedEntries(t, project) {
			if entry.ID == id {
				return string(entry.Status)
			}
		}

		t.Fatalf("no stored result for %q", id)

		return ""
	}

	after := status(&RunOptions{})
	if fresh := status(&RunOptions{Fresh: true}); after != fresh {
		t.Errorf("after a run that saw it killed: %s, with no stored results: %s", after, fresh)
	}
}
