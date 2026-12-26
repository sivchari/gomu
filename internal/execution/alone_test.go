package execution

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/testenv"
)

const aloneSrc = `package m

func Add(a, b int) int { return a + b }

func Sub(a, b int) int { return a - b }
`

// aloneModule is a module with a quick test for each function of aloneSrc and a
// test that stands for a slow one: it leaves marker behind when it runs. extra
// is added to the test file.
func aloneModule(t *testing.T, extra string) (*analysis.BuildContext, []mutation.Mutant, string) {
	t.Helper()

	marker := filepath.Join(t.TempDir(), "slow")
	test := `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("Add")
	}
}

func TestSub(t *testing.T) {
	if Sub(5, 3) != 2 {
		t.Fatal("Sub")
	}
}

func TestSlow(t *testing.T) {
	os.WriteFile(` + strconv.Quote(marker) + `, nil, 0o600)
}
` + extra

	bc, mutants := module(t, map[string]string{"a.go": aloneSrc, "a_test.go": test}, "a.go")

	return bc, mutants, marker
}

// killersBy gives every mutant of a function of byFunction its test.
func killersBy(mutants []mutation.Mutant, byFunction map[string]string) map[string]string {
	killers := make(map[string]string)

	for _, m := range mutants {
		if name, ok := byFunction[m.Function]; ok {
			killers[m.ID] = name
		}
	}

	return killers
}

// aloneRun runs mutants with killers, in a package whose tests need not run.
func aloneRun(t *testing.T, bc *analysis.BuildContext, mutants []mutation.Mutant, killers map[string]string) ([]mutation.Result, *Engine) {
	t.Helper()

	e := engineFor(t, bc, ModeSchemata)
	e.SetWarnWriter(io.Discard)
	e.SetPriorKillers(killers)
	e.SetBaselineOptional([]string{filepath.Dir(mutants[0].FilePath)})

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	return results, e
}

// ran reports whether the slow test of aloneModule ran.
func ran(t *testing.T, marker string) bool {
	t.Helper()

	_, err := os.Stat(marker)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	return err == nil
}

// wantKilledBy fails unless every mutant was killed by the test of its function.
func wantKilledBy(t *testing.T, results []mutation.Result, byFunction map[string]string) {
	t.Helper()

	for _, r := range results {
		if r.Status != mutation.StatusKilled || r.KilledBy != byFunction[r.Mutant.Function] {
			t.Errorf("%s %s: %s by %q (%s), want KILLED by %s", r.Mutant.Function, r.Mutant.Description,
				r.Status, r.KilledBy, r.Error, byFunction[r.Mutant.Function])
		}
	}
}

var aloneKillers = map[string]string{"Add": "TestAdd", "Sub": "TestSub"}

// TestAlone_EveryKillerStillKills_NothingElseRuns checks that a package whose
// mutants are all killed by their stored killers runs nothing but those, also
// when another of its tests fails without any mutant, which is then not said.
func TestAlone_EveryKillerStillKills_NothingElseRuns(t *testing.T) {
	t.Parallel()

	bc, mutants, marker := aloneModule(t, "\nfunc TestBroken(t *testing.T) { t.Fatal(\"broken\") }\n")

	results, e := aloneRun(t, bc, mutants, killersBy(mutants, aloneKillers))

	wantKilledBy(t, results, aloneKillers)

	if ran(t, marker) {
		t.Error("the slow test ran")
	}

	stats := e.Stats()
	for _, p := range []Phase{PhaseBaseline, PhaseCopy, PhaseList} {
		if n := stats.Phases[p].Processes; n != 0 {
			t.Errorf("%d %s processes, want none", n, p)
		}
	}

	// Each killer once with recording and, after it has killed, once without,
	// however many mutants it decides.
	for p, want := range map[Phase]int{PhaseRecord: 2, PhaseAlone: 2, PhaseMutants: len(mutants)} {
		if n := stats.Phases[p].Processes; n != want {
			t.Errorf("%d %s processes, want %d", n, p, want)
		}
	}

	if stats.KillerFirst != len(mutants) {
		t.Errorf("KillerFirst = %d, want %d", stats.KillerFirst, len(mutants))
	}

	if f := e.Failures(); len(f) != 0 {
		t.Errorf("failures %v, want none", f)
	}

	for _, r := range results {
		if !sameSet(r.CoveredBy, []string{r.KilledBy}) {
			t.Errorf("covered by %v, want the killer alone", r.CoveredBy)
		}
	}
}

// TestAlone_MutantWithoutKiller_EverythingRuns checks that a package with a
// mutant no run saw killed is run as usual, so that it survives only what all
// its tests let survive.
func TestAlone_MutantWithoutKiller_EverythingRuns(t *testing.T) {
	t.Parallel()

	bc, mutants, marker := aloneModule(t, "")

	results, e := aloneRun(t, bc, mutants, killersBy(mutants, map[string]string{"Add": "TestAdd"}))

	wantKilledBy(t, results, aloneKillers)

	if !ran(t, marker) {
		t.Error("the slow test did not run")
	}

	if n := e.Stats().Phases[PhaseBaseline].Processes; n == 0 {
		t.Error("no baseline ran")
	}
}

// TestAlone_StaleKiller_FallsBack checks that a test that no longer kills, one
// that does not reach the mutant and one that is gone decide nothing.
func TestAlone_StaleKiller_FallsBack(t *testing.T) {
	t.Parallel()

	for name, killer := range map[string]string{
		"survives":         "TestZero",
		"does not reach":   "TestSub",
		"is not there now": "TestGone",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			bc, mutants, marker := aloneModule(t, "\nfunc TestZero(t *testing.T) {\n\tif Add(1, 1) > 100 {\n\t\tt.Fatal(\"Add\")\n\t}\n}\n")

			results, _ := aloneRun(t, bc, mutants, killersBy(mutants, map[string]string{"Add": killer, "Sub": "TestSub"}))

			wantKilledBy(t, results, aloneKillers)

			if !ran(t, marker) {
				t.Error("the slow test did not run")
			}
		})
	}
}

// TestAlone_SomeDecided_TheRestRuns checks that the mutants decided before one
// that could not be keep their verdicts, and that the rest is run as usual.
func TestAlone_SomeDecided_TheRestRuns(t *testing.T) {
	t.Parallel()

	bc, mutants, marker := aloneModule(t, "")

	// The mutants of Add come first.
	results, e := aloneRun(t, bc, mutants, killersBy(mutants, map[string]string{"Add": "TestAdd", "Sub": "TestAdd"}))

	wantKilledBy(t, results, aloneKillers)

	if !ran(t, marker) {
		t.Error("the slow test did not run")
	}

	if stats := e.Stats(); stats.Switched != len(mutants) {
		t.Errorf("Switched = %d, want each of the %d mutants once", stats.Switched, len(mutants))
	}
}

// TestAlone_KillerFailsWithoutMutant_ReportsThePackage checks that a stored
// killer that fails on the original code kills nothing, and that the package's
// failure is found and said.
func TestAlone_KillerFailsWithoutMutant_ReportsThePackage(t *testing.T) {
	t.Parallel()

	bc, mutants, _ := aloneModule(t, "\nfunc TestBroken(t *testing.T) {\n\tAdd(1, 1)\n\tt.Fatal(\"broken\")\n}\n")

	results, e := aloneRun(t, bc, mutants, killersBy(mutants, map[string]string{"Add": "TestBroken", "Sub": "TestSub"}))

	for _, r := range results {
		if r.Status != mutation.StatusError {
			t.Errorf("%s: %s, want ERROR", r.Mutant.Description, r.Status)
		}
	}

	if f := e.Failures(); len(f) != 1 {
		t.Errorf("failures %v, want one", f)
	}
}

// TestAlone_KillerNeedsAnotherTest_FallsBack checks that a test that does not
// pass when it runs alone decides nothing.
func TestAlone_KillerNeedsAnotherTest_FallsBack(t *testing.T) {
	t.Parallel()

	extra := `
var ready bool

func TestPrepare(t *testing.T) { ready = true }

func TestPrepared(t *testing.T) {
	if !ready || Add(1, 2) != 3 {
		t.Fatal("Add")
	}
}
`
	bc, mutants, marker := aloneModule(t, extra)

	results, _ := aloneRun(t, bc, mutants, killersBy(mutants, map[string]string{"Add": "TestPrepared", "Sub": "TestSub"}))

	for _, r := range results {
		if r.Status != mutation.StatusKilled {
			t.Errorf("%s: %s, want KILLED", r.Mutant.Description, r.Status)
		}
	}

	if !ran(t, marker) {
		t.Error("the slow test did not run")
	}
}

// TestAlone_KillerWritesTheSource_FallsBack checks that a test that writes to
// the source directory by its full path is not trusted alone, since what one of
// its runs leaves there the next one finds.
func TestAlone_KillerWritesTheSource_FallsBack(t *testing.T) {
	// With -trimpath, runtime.Caller gives no full path to write by.
	t.Setenv("GOFLAGS", testenv.OriginalGOFLAGS())

	extra := `
func TestWrites(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	os.WriteFile(filepath.Join(filepath.Dir(file), "written"), []byte(strconv.Itoa(Add(1, 2))), 0o600)
	if Add(1, 2) != 3 {
		t.Fatal("Add")
	}
}
`
	marker := filepath.Join(t.TempDir(), "slow")
	test := `package m

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

func TestSub(t *testing.T) {
	if Sub(5, 3) != 2 {
		t.Fatal("Sub")
	}
}

func TestSlow(t *testing.T) {
	os.WriteFile(` + strconv.Quote(marker) + `, nil, 0o600)
}
` + extra

	bc, mutants := module(t, map[string]string{"a.go": aloneSrc, "a_test.go": test}, "a.go")

	results, _ := aloneRun(t, bc, mutants, killersBy(mutants, map[string]string{"Add": "TestWrites", "Sub": "TestSub"}))

	wantKilledBy(t, results, map[string]string{"Add": "TestWrites", "Sub": "TestSub"})

	if !ran(t, marker) {
		t.Error("the slow test did not run")
	}
}

// TestAlone_KillerPassesOnlyOnce_DecidesNothing checks that a test that leaves
// something outside the module behind, and then fails whatever the mutant does,
// does not count as killing it.
func TestAlone_KillerPassesOnlyOnce_DecidesNothing(t *testing.T) {
	t.Parallel()

	left := filepath.Join(t.TempDir(), "left")
	extra := `
func TestOnce(t *testing.T) {
	Add(1, 2)
	if _, err := os.Stat(` + strconv.Quote(left) + `); err == nil {
		t.Fatal("left by another run")
	}
	os.WriteFile(` + strconv.Quote(left) + `, nil, 0o600)
}
`
	bc, mutants, _ := aloneModule(t, extra)

	results, e := aloneRun(t, bc, mutants, killersBy(mutants, map[string]string{"Add": "TestOnce", "Sub": "TestSub"}))

	for _, r := range results {
		if r.Status == mutation.StatusKilled && r.KilledBy == "TestOnce" {
			t.Errorf("%s: killed by a test that only passes once", r.Mutant.Description)
		}
	}

	// It fails in the package's own run too, which is what is wrong with it.
	if f := e.Failures(); len(f) != 1 {
		t.Errorf("failures %v, want one", f)
	}
}

// TestAlone_SiteRunBeforeAnyTest_Decided checks that a mutant the package runs
// while it is set up is reached by its killer.
func TestAlone_SiteRunBeforeAnyTest_Decided(t *testing.T) {
	t.Parallel()

	src := `package m

var four = double(2)

func double(x int) int { return x * 2 }
`
	test := `package m

import "testing"

func TestFour(t *testing.T) {
	if four != 4 {
		t.Fatal(four)
	}
}

func TestOther(t *testing.T) {}
`
	bc, mutants := module(t, map[string]string{"a.go": src, "a_test.go": test}, "a.go")
	i := mutantAt(t, mutants, src, "func double", "*", "/")

	results, e := aloneRun(t, bc, mutants[i:i+1], map[string]string{mutants[i].ID: "TestFour"})

	wantKilledBy(t, results, map[string]string{"double": "TestFour"})

	if n := e.Stats().Phases[PhaseBaseline].Processes; n != 0 {
		t.Errorf("%d baseline processes, want none", n)
	}
}
