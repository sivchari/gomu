package execution

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

const unreliableSrc = addSrc + `
// Lone is run by TestFlaky alone.
func Lone(x int) int { return x + 1 }

// Half is run by TestFlaky and by TestHalf, which does not look.
func Half(x int) int { return x / 2 }

// Size has a mutant that cannot be switched at run time.
func Size() int {
	const n = 2 * 3

	return n
}

// Width has a mutant that cannot be switched either, which no test looks at.
func Width() int {
	const w = 4 + 1

	return w
}
`

// unreliableTest has TestFlaky, which fails where FAILS says.
const unreliableTest = `package m

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

var _, _ = strings.Contains, syscall.Open

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 || Size() != 6 {
		t.Fatal("Add")
	}
}

func TestHalf(t *testing.T) { _ = Half(4) }

func TestFlaky(t *testing.T) {
	if FAILS {
		t.Fatal("flaky")
	}

	if Lone(1) != 2 || Half(4) != 2 || Width() < 0 {
		t.Fatal("TestFlaky")
	}
}
`

// Conditions under which TestFlaky fails.
const (
	// failsOriginal is every "go test" of the original code, and no run of
	// the package with its mutants switched in.
	failsOriginal = `os.Getenv("GOMU_ACTIVE") == "" && os.Getenv("GOMU_RECORD") == ""`
	// failsOnce is the first run in the source directory that records nothing.
	failsOnce = `func() bool {
		if wd, _ := os.Getwd(); os.Getenv("GOMU_RECORD") != "" || strings.Contains(wd, "copies") {
			return false
		}

		_, err := syscall.Open(MARKER, syscall.O_CREAT|syscall.O_EXCL|syscall.O_WRONLY, 0o600)

		return err == nil
	}()`
)

// unreliableRun runs the mutants of the fixture whose TestFlaky fails under
// the condition fails.
func unreliableRun(t *testing.T, mode Mode, fails string, args ...string) ([]mutation.Result, []mutation.Mutant, *Engine) {
	t.Helper()

	fails = strings.Replace(fails, "MARKER", `"`+t.TempDir()+`/once"`, 1)
	test := strings.Replace(unreliableTest, "FAILS", fails, 1)

	if len(args) > 0 {
		test += "\nfunc TestBad(t *testing.T) { t.Fatal(\"bad\") }\n"
	}

	bc, mutants := module(t, map[string]string{"a.go": unreliableSrc, "a_test.go": test}, "a.go")
	e := engineFor(t, bc, mode, args...)
	e.SetWarnWriter(io.Discard)

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	return results, mutants, e
}

func TestOriginalDuration_IncludesBuildWhenAnUnreliableTestFails(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	e := &Engine{seen: make(map[string]*seen)}
	e.observe(dir, mutation.Result{Status: mutation.StatusSurvived, Output: "--- PASS: TestFlaky (0.00s)\n", ExecutionTime: 500}, true)

	for _, tt := range []struct{ original, want int64 }{{800, 800}, {300, 500}} {
		base := mutation.Result{Status: mutation.StatusKilled, Output: "--- FAIL: TestFlaky (0.00s)\n", ExecutionTime: tt.original}
		e.observeOriginal(dir, base)

		if took, ok := e.originalDuration(dir, base); !ok || took != time.Duration(tt.want)*time.Millisecond {
			t.Errorf("original took %dms including build: got %v, %v, want %dms, true", tt.original, took, ok, tt.want)
		}
	}
}

// TestUnreliable_ATestThatAlsoPassesWithoutAMutantIsLeftOut checks that a test
// that failed without a mutant once, and passed so too, judges no mutant and
// does not fail its package.
func TestUnreliable_ATestThatAlsoPassesWithoutAMutantIsLeftOut(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, fails string
		args        []string
	}{
		{name: "fails on the original code only", fails: failsOriginal},
		{name: "fails once", fails: failsOnce},
		// The flag of the user's still leaves out what it did.
		{name: "with a -skip of the user's", fails: failsOriginal, args: []string{"-skip=TestBad"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			results, mutants, e := unreliableRun(t, ModeSchemata, tt.fails, tt.args...)

			if failures := e.Failures(); len(failures) != 0 {
				t.Fatalf("failures: %+v", failures)
			}

			left := e.Unreliable()
			if len(left) != 1 || left[0].Name != "TestFlaky" || !strings.Contains(left[0].Excerpt, "FAIL: TestFlaky") {
				t.Fatalf("left out: %+v", left)
			}

			at := func(where, original, mutated string) mutation.Result {
				return results[mutantAt(t, mutants, unreliableSrc, where, original, mutated)]
			}

			for where, got := range map[string]mutation.Result{
				"Add":  at("func Add", "+", "-"),
				"Size": at("const n", "*", "/"),
			} {
				if got.Status != mutation.StatusKilled {
					t.Errorf("%s: %s (%s), want KILLED", where, got.Status, got.Error)
				}
			}

			lone := at("func Lone", "+", "-")

			switch {
			// With -skip every test runs for each mutant, so which run a
			// mutant is not known.
			case len(tt.args) > 0:
				if lone.Status != mutation.StatusSurvived || !slices.Equal(lone.LeftOut, []string{"TestFlaky"}) {
					t.Errorf("Lone: %s, left out %v", lone.Status, lone.LeftOut)
				}
			case lone.Status != mutation.StatusError || !strings.Contains(lone.Error, "only TestFlaky"):
				t.Errorf("Lone: %s (%s), want an error for only TestFlaky running it", lone.Status, lone.Error)
			}

			// Width is built on its own, and that run leaves it out too.
			for where, got := range map[string]mutation.Result{
				"Half":  at("func Half", "/", "*"),
				"Width": at("const w", "+", "-"),
			} {
				if got.Status != mutation.StatusSurvived || !slices.Equal(got.LeftOut, []string{"TestFlaky"}) {
					t.Errorf("%s: %s (%s), left out %v", where, got.Status, got.Error, got.LeftOut)
				}
			}
		})
	}
}

// TestUnreliable_ATestThatFailsInEveryRunFailsThePackage checks that without a
// run in which the test passed, its failing still says the tests do not pass.
func TestUnreliable_ATestThatFailsInEveryRunFailsThePackage(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		mode  Mode
		fails string
	}{
		{"it always fails", ModeSchemata, "true"},
		// Built one by one, the tests only ever run on the original code.
		{"no run ever passed", ModeOverlay, failsOriginal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			results, _, e := unreliableRun(t, tt.mode, tt.fails)

			if len(e.Failures()) != 1 || len(e.Unreliable()) != 0 {
				t.Fatalf("failures %+v, left out %+v", e.Failures(), e.Unreliable())
			}

			for _, r := range results {
				if r.Status != mutation.StatusError && r.Status != mutation.StatusNotViable {
					t.Errorf("%s: %s", r.Mutant.Description, r.Status)
				}
			}
		})
	}
}

// TestUnreliable_PassesOfGoTestDoNotCountForTheSwitchedBuild has a test that
// fails in the build of all mutants and passes "go test", which with -v says
// so: it is not unreliable, and judges what is built on its own.
func TestUnreliable_PassesOfGoTestDoNotCountForTheSwitchedBuild(t *testing.T) {
	t.Parallel()

	const src = `package m

func Add(a, b int) int { return a + b }

func Sub(a, b int) int { return a - b }
`

	// TestSwitched alone runs Sub.
	const test = `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("Add")
	}
}

func TestSwitched(t *testing.T) {
	if os.Getenv("GOMU_ACTIVE") != "" {
		t.Fatal("switched")
	}

	if Sub(5, 3) != 2 {
		t.Fatal("Sub")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": src, "a_test.go": test}, "a.go")
	results, e, _ := selectionRun(t, bc, mutants, true, "-v")

	if builds := e.Stats().Builds; builds != 1 {
		t.Fatalf("%d builds, want 1", builds)
	}

	if names := e.UnreliableIn(filepath.Dir(mutants[0].FilePath)); len(names) != 0 {
		t.Errorf("unreliable: %v", names)
	}

	got := results[mutantAt(t, mutants, src, "func Sub", "-", "+")]
	if got.Status != mutation.StatusKilled {
		t.Errorf("Sub: %s (%s), want killed", got.Status, got.Error)
	}
}
