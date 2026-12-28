package execution

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/testenv"
)

// fixedDirTest makes a directory of a fixed name in the package directory and
// fails when another process is using it, as TestDeadcodeElimination of cobra
// does.
const fixedDirTest = `package m

import (
	"os"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if err := os.Mkdir("busy", 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove("busy")

	time.Sleep(200 * time.Millisecond)

	if Add(1, 0) != 1 {
		t.Fatal("wrong")
	}
}
`

// sharedPathTest fails when another process holds the path, which no copy of
// the module separates.
const sharedPathTest = `package m

import (
	"os"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if err := os.Mkdir(PATH, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(PATH)

	time.Sleep(200 * time.Millisecond)

	if Add(1, 0) != 1 {
		t.Fatal("wrong")
	}
}
`

// survivor is a function whose mutants the test above cannot tell apart, so
// that any of them reported killed was killed by another process.
const survivor = `package m

func Add(a, b int) int {
	if b > 100 {
		return a - b
	}
	return a + b
}
`

// runIsolated runs the mutants of the module with four workers and returns
// the results and what was warned.
func runIsolated(t *testing.T, mode Mode, files map[string]string) ([]mutation.Result, string) {
	t.Helper()

	bc, mutants := module(t, files, "a.go")
	e := engineFor(t, bc, mode)

	var warnings strings.Builder

	e.SetWarnWriter(&warnings)

	results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	return results, warnings.String()
}

// TestRunAll_FixedPathsInThePackageDirectoryDoNotCollide runs tests that
// would fail for each other in one directory.
func TestRunAll_FixedPathsInThePackageDirectoryDoNotCollide(t *testing.T) {
	t.Parallel()

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			results, warnings := runIsolated(t, mode, map[string]string{"a.go": survivor, "a_test.go": fixedDirTest})

			survived := 0

			for _, r := range results {
				if r.Status == mutation.StatusSurvived {
					survived++
				}

				if strings.Contains(r.Output, "file exists") {
					t.Errorf("%s was killed by another process: %s", r.Mutant.Description, r.Output)
				}
			}

			if survived == 0 {
				t.Errorf("no mutant survived: %+v", results)
			}

			if strings.Contains(warnings, "Note:") {
				t.Errorf("warnings: %s", warnings)
			}
		})
	}
}

// TestRunAll_TestsThatShareAPathRunOneAtATime shares a path outside the
// module, which the baseline finds.
func TestRunAll_TestsThatShareAPathRunOneAtATime(t *testing.T) {
	t.Parallel()

	shared := filepath.Join(t.TempDir(), "busy")
	test := strings.ReplaceAll(sharedPathTest, "PATH", "`"+shared+"`")

	results, warnings := runIsolated(t, ModeSchemata, map[string]string{"a.go": survivor, "a_test.go": test})

	for _, r := range results {
		if strings.Contains(r.Output, "file exists") {
			t.Errorf("%s was killed by another process: %s", r.Mutant.Description, r.Output)
		}
	}

	if !strings.Contains(warnings, "one process at a time") {
		t.Errorf("no note that the processes run one at a time: %q", warnings)
	}
}

// TestRunAll_FewWorkersDoNotRunTestsAtOnce checks that one worker never
// starts two test processes at a time, including during the check of copies.
func TestRunAll_FewWorkersDoNotRunTestsAtOnce(t *testing.T) {
	t.Parallel()

	shared := t.TempDir()
	test := `package m

import (
	"os"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	lock := ` + strconv.Quote(filepath.Join(shared, "lock")) + `
	if err := os.Mkdir(lock, 0o700); err != nil {
		os.WriteFile(` + strconv.Quote(filepath.Join(shared, "overlap")) + `, nil, 0o600)
	} else {
		defer os.Remove(lock)
		time.Sleep(200 * time.Millisecond)
	}
	if Add(1, 2) != 3 {
		t.Error("wrong")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": survivor, "a_test.go": test}, "a.go")

	if _, err := engineFor(t, bc, ModeSchemata).RunAll(context.Background(), mutants, 1, 60, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(shared, "overlap")); err == nil {
		t.Error("two processes of the tests ran at once with one worker")
	}
}

// TestRunAll_TestsThatNeedTheSourceDirectoryRunInIt reads what a copy leaves
// out.
func TestRunAll_TestsThatNeedTheSourceDirectoryRunInIt(t *testing.T) {
	t.Parallel()

	test := `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if _, err := os.Stat(".git"); err != nil {
		t.Skip("not a checkout")
	}
	if Add(1, 2) != 3 {
		t.Fatal("wrong")
	}
}
`

	results, warnings := runIsolated(t, ModeSchemata, map[string]string{"a.go": survivor, "a_test.go": test, ".git/HEAD": "ref"})

	killed := 0

	for _, r := range results {
		if r.Status == mutation.StatusKilled {
			killed++
		}
	}

	if killed == 0 || !strings.Contains(warnings, "in the source directory, not in copies") {
		t.Errorf("%d mutants killed, warnings %q", killed, warnings)
	}
}

// TestRunAll_WhatAMutantWritesDoesNotReachTheNext makes a test leave a file
// behind only when the code is mutated.
func TestRunAll_WhatAMutantWritesDoesNotReachTheNext(t *testing.T) {
	t.Parallel()

	test := `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if _, err := os.Stat("left"); err == nil {
		t.Fatal("a file another run left")
	}
	if Add(1, 2) != 3 {
		os.WriteFile("left", nil, 0o600)
		t.Fatal("wrong")
	}
}
`

	bc, mutants := module(t, map[string]string{"a.go": survivor, "a_test.go": test}, "a.go")
	e := engineFor(t, bc, ModeSchemata)

	results, err := e.RunAll(context.Background(), mutants, 1, 60, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range results {
		if strings.Contains(r.Output, "a file another run left") {
			t.Errorf("%s saw what another mutant wrote", r.Mutant.Description)
		}
	}

	if e.Stats().Restored == 0 {
		t.Error("no copy was restored")
	}

	if _, err := os.Stat(filepath.Join(filepath.Dir(mutants[0].FilePath), "left")); err == nil {
		t.Error("a mutant's test wrote into the source directory")
	}
}

// TestRunAll_TestsThatWriteOneFileBothWaysRunOneAtATime writes a file both in
// the directory the tests run in and beside its own source file.
func TestRunAll_TestsThatWriteOneFileBothWaysRunOneAtATime(t *testing.T) {
	// With -trimpath, runtime.Caller gives no full path to write by.
	t.Setenv("GOFLAGS", testenv.OriginalGOFLAGS())

	test := `package m

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAdd(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	os.WriteFile("seen", []byte(os.Args[0]), 0o600)
	os.WriteFile(filepath.Join(filepath.Dir(file), "seen"), []byte(os.Args[0]), 0o600)
	if Add(1, 2) != 3 {
		t.Fatal("wrong")
	}
}
`

	_, warnings := runIsolated(t, ModeSchemata, map[string]string{"a.go": survivor, "a_test.go": test})

	if !strings.Contains(warnings, "one process at a time") || !strings.Contains(warnings, "seen") {
		t.Errorf("no note about the file the tests write: %q", warnings)
	}
}

// TestRunAll_TestsThatWriteByFullPathRunOneAtATime writes beside its own
// source file, which it finds by runtime.Caller: the copy does not hold that
// write, and the run says so.
func TestRunAll_TestsThatWriteByFullPathRunOneAtATime(t *testing.T) {
	// With -trimpath, runtime.Caller gives no full path to write by.
	t.Setenv("GOFLAGS", testenv.OriginalGOFLAGS())

	test := `package m

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAdd(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	os.WriteFile(filepath.Join(filepath.Dir(file), "seen"), []byte(os.Args[0]), 0o600)
	if Add(1, 2) != 3 {
		t.Fatal("wrong")
	}
}
`

	_, warnings := runIsolated(t, ModeSchemata, map[string]string{"a.go": survivor, "a_test.go": test})

	if !strings.Contains(warnings, "one process at a time") || !strings.Contains(warnings, "seen") {
		t.Errorf("no note about the file the tests write: %q", warnings)
	}
}
