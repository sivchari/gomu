package gomu

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
)

const (
	aloneModule = "module example.com/alone\n\ngo 1.22\n"

	aloneSource = `package calc

func Add(a, b int) int { return a + b }

func Sub(a, b int) int { return a - b }
`
)

// aloneTests are a test for each function of aloneSource and one that stands for
// a slow one, which leaves marker behind when it runs. add is what TestAdd
// expects of Add(2, 3).
func aloneTests(marker, add string) string {
	// Through syscall, which unlike os does not log it: the marker is for the
	// test that looks for it, not something the package's tests read.
	return `package calc

import (
	"syscall"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(2, 3) != ` + add + ` && Add(2, 3) != 5 {
		t.Fatal("Add")
	}
}

func TestSub(t *testing.T) {
	if Sub(5, 3) != 2 {
		t.Fatal("Sub")
	}
}

func TestSlow(t *testing.T) {
	if fd, err := syscall.Open(` + strconv.Quote(marker) + `, syscall.O_CREAT|syscall.O_WRONLY, 0o600); err == nil {
		syscall.Close(fd)
	}
}
`
}

// aloneProject writes a module of one package with extra added to its source,
// and returns it and the file its slow test leaves behind.
func aloneProject(t *testing.T, extra string) (project, marker string) {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	marker = filepath.Join(t.TempDir(), "slow")

	writeProjectFile(t, project, "go.mod", aloneModule)
	writeProjectFile(t, project, "calc.go", aloneSource+extra)
	writeProjectFile(t, project, "calc_test.go", aloneTests(marker, "5"))

	return project, marker
}

// slowRan reports whether the slow test ran since it was last asked.
func slowRan(t *testing.T, marker string) bool {
	t.Helper()

	err := os.Remove(marker)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	return err == nil
}

// baselines is how many times the run ran the tests of a package as a whole.
func (r reuseRun) baselines() int {
	phases := r.engine.executor.Stats().Phases

	return phases[execution.PhaseBaseline].Processes + phases[execution.PhaseCopy].Processes
}

// TestRun_AnEarlierKillSkipsNoTest checks that a mutant that was killed before
// and has to run again is judged as in a first run: the tests of its package run
// as a whole, whatever killed it then.
func TestRun_AnEarlierKillSkipsNoTest(t *testing.T) {
	project, marker := aloneProject(t, "")

	first := runProject(t, project, &RunOptions{})
	requireOK(t, first)
	slowRan(t, marker)

	// A new variable may change what any function does.
	writeProjectFile(t, project, "calc.go", aloneSource+"\nvar unused int\n")

	second := runProject(t, project, &RunOptions{})
	requireOK(t, second)

	if !slowRan(t, marker) || second.baselines() == 0 {
		t.Errorf("the tests of the package did not run (%d baselines)\n%s", second.baselines(), second.output)
	}

	want := statuses(first.summary.Results)
	for _, res := range second.summary.Results {
		if res.Reused || res.Status != want[res.Mutant.ID] {
			t.Errorf("%s: %s, reused %v; the first run said %s",
				res.Mutant.Description, res.Status, res.Reused, want[res.Mutant.ID])
		}
	}
}

// TestRun_ReusedUncovered_TestsStillRun checks that a package with both reused
// and fresh verdicts runs a baseline.
func TestRun_ReusedUncovered_TestsStillRun(t *testing.T) {
	const half = "\nfunc Half(x int) int { return x / 2 }\n"

	project, marker := aloneProject(t, half)

	first := runProject(t, project, &RunOptions{})
	requireOK(t, first)
	slowRan(t, marker)

	// Adding another uncalled function preserves Half's baseline coverage.
	writeProjectFile(t, project, "calc.go", aloneSource+half+"\nfunc Double(x int) int { return x * 2 }\n")

	second := runProject(t, project, &RunOptions{})
	requireOK(t, second)

	if second.executed() == 0 {
		t.Fatalf("nothing ran again\n%s", second.output)
	}

	var reused bool

	for _, result := range second.summary.Results {
		if result.Mutant.Function == "Half" && result.Status == mutation.StatusNotCovered {
			if !result.Reused {
				t.Errorf("uncovered mutant %s was run again", result.Mutant.ID)
			}

			reused = true
		}
	}

	if !reused {
		t.Fatal("Half has no uncovered mutant")
	}

	if !slowRan(t, marker) || second.baselines() == 0 {
		t.Errorf("the tests of the package did not run (%d baselines)\n%s", second.baselines(), second.output)
	}
}
