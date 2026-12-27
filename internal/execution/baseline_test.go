package execution

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

// envReadingTest asks for every variable gomu sets for the tests, and for one
// of the package's own.
const envReadingTest = `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	for _, name := range []string{
		"APP_MODE", "TMPDIR", "TMP", "TEMP", "GOTMPDIR", "PWD",
		"GOMU_ACTIVE", "GOMU_RECORD", "GOMU_MEMORY_LIMIT", "GOMU_CPU_LIMIT",
	} {
		_ = os.Getenv(name)
	}

	if Add(1, 2) != 3 {
		t.Fatal("add")
	}
}
`

func TestReads_LeavesOutWhatGomuSets(t *testing.T) {
	t.Parallel()

	// A map each: module adds to the one it is given.
	files := func() map[string]string {
		return map[string]string{"a.go": "package m\n\nfunc Add(a, b int) int { return a + b }\n", "a_test.go": envReadingTest}
	}

	cases := map[string]func(t *testing.T) (*Engine, string){
		"go test": func(t *testing.T) (*Engine, string) {
			t.Helper()

			dir := newTestModule(t, files())
			e := engineFor(t, nil, ModeSchemata)

			if err := e.CheckPackages(context.Background(), []string{dir}, 1, 60); err != nil {
				t.Fatal(err)
			}

			return e, dir
		},
		"test binary": func(t *testing.T) (*Engine, string) {
			t.Helper()

			bc, mutants := module(t, files(), "a.go")
			e := engineFor(t, bc, ModeSchemata)

			if _, err := e.RunAll(context.Background(), mutants, 1, 60, nil); err != nil {
				t.Fatal(err)
			}

			return e, filepath.Dir(mutants[0].FilePath)
		},
	}

	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			e, dir := run(t)

			reads, ok := e.Reads(dir)
			if !ok {
				t.Fatalf("no record of what the tests read; failure: %+v", e.Failure(dir))
			}

			if !slices.Contains(reads.Env, "APP_MODE") {
				t.Errorf("Env = %v, want APP_MODE in it", reads.Env)
			}

			for _, set := range []string{"TMPDIR", "TMP", "TEMP", "GOTMPDIR", "PWD", "GOMU_ACTIVE", "GOMU_RECORD", "GOMU_MEMORY_LIMIT", "GOMU_CPU_LIMIT"} {
				if slices.Contains(reads.Env, set) {
					t.Errorf("Env = %v, want %s, which gomu sets, left out", reads.Env, set)
				}
			}
		})
	}
}

// TestCheckPackages_ADeadlockIsSeenAndLeavesNoReads runs tests that log what
// they read and have no timeout of their own.
func TestCheckPackages_ADeadlockIsSeenAndLeavesNoReads(t *testing.T) {
	t.Parallel()

	dir := newTestModule(t, map[string]string{
		"a.go": "package m\n",
		"a_test.go": `package m

import (
	"os"
	"sync"
	"testing"
)

func TestStuck(t *testing.T) {
	_ = os.Getenv("APP_MODE")

	var mu sync.Mutex

	mu.Lock()
	mu.Lock()
}
`,
	})

	e := engineFor(t, nil, ModeSchemata)

	if err := e.CheckPackages(context.Background(), []string{dir}, 1, 60); err != nil {
		t.Fatal(err)
	}

	// One not seen at once would have run into the limit instead.
	if f := e.Failure(dir); f == nil || f.Kind != FailureTests {
		t.Errorf("Failure() = %+v, want the tests to fail", f)
	}

	if reads, ok := e.Reads(dir); ok {
		t.Errorf("Reads() = %+v of a run that did not pass", reads)
	}
}
