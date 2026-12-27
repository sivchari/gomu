package gomu

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/results"
)

// skippedTests is how the output starts to say that tests were not run again.
const skippedTests = "Did not rerun the tests of 1 package(s)"

// forgetPassed removes what the stored results say about tests that passed, as
// in a file of a gomu that did not say it.
func forgetPassed(t *testing.T, project string) {
	t.Helper()

	path := filepath.Join(project, ".gomu", "results.json")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var file map[string]any

	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}

	if file["passed"] == nil {
		t.Fatalf("the results say nothing of passed tests:\n%s", data)
	}

	delete(file, "passed")

	if data, err = json.Marshal(file); err != nil {
		t.Fatal(err)
	}

	writeFile(t, path, string(data))
}

// TestRun_UnchangedPackagesDoNotRunTheirTestsAgain follows one package through
// runs that have no mutant to run.
func TestRun_UnchangedPackagesDoNotRunTheirTestsAgain(t *testing.T) {
	project, marker := aloneProject(t, "")

	run := func(name string, opts *RunOptions, ran bool) {
		t.Helper()

		r := runProject(t, project, opts)
		requireOK(t, r)

		if got := slowRan(t, marker); got != ran {
			t.Errorf("%s: the tests of the package ran = %v, want %v\n%s", name, got, ran, r.output)
		}

		if got := strings.Contains(r.output, skippedTests); got == ran {
			t.Errorf("%s: the output says the tests were skipped = %v\n%s", name, got, r.output)
		}
	}

	first := runProject(t, project, &RunOptions{})
	requireOK(t, first)

	if !slowRan(t, marker) {
		t.Fatal("the first run did not run the tests")
	}

	run("nothing changed", &RunOptions{}, false)

	writeProjectFile(t, project, "calc.go", "// Package calc calculates.\n"+aloneSource)
	run("a comment added", &RunOptions{}, false)

	run("--fresh", &RunOptions{Fresh: true}, true)
	run("after --fresh", &RunOptions{}, false)

	forgetPassed(t, project)
	run("results that do not say the tests passed", &RunOptions{}, true)
	run("after those", &RunOptions{}, false)
}

// A file the tests read is watched by what it holds, although it is neither
// source nor test data, and from the first run on.
func TestRun_ChangedFileTheTestsReadRunsThemAgain(t *testing.T) {
	project, marker := aloneProject(t, "")

	writeProjectFile(t, project, "fixtures/want", "ok")
	writeProjectFile(t, project, "fixture_test.go", `package calc

import (
	"os"
	"testing"
)

func TestFixture(t *testing.T) {
	if got, err := os.ReadFile("fixtures/want"); err != nil || string(got) != "ok" {
		t.Fatal("fixture")
	}
}
`)

	requireOK(t, runProject(t, project, &RunOptions{}))
	slowRan(t, marker)

	// A new checkout of the same content.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(project, "fixtures", "want"), later, later); err != nil {
		t.Fatal(err)
	}

	r := runProject(t, project, &RunOptions{})
	requireOK(t, r)

	if slowRan(t, marker) || !strings.Contains(r.output, skippedTests) {
		t.Errorf("the tests of the package ran again\n%s", r.output)
	}

	writeProjectFile(t, project, "fixtures/want", "changed")

	if r := runProject(t, project, &RunOptions{}); !errors.Is(r.err, ErrTestsDoNotPass) {
		t.Errorf("err = %v, want ErrTestsDoNotPass\n%s", r.err, r.output)
	}
}

// Where the tests fail with the mutants switched in and pass without them,
// which of the two says more is not known, so nothing is kept of that run.
func TestRun_TestsThatFailSwitchedInAreNotStoredAsPassed(t *testing.T) {
	project, marker := aloneProject(t, "")

	writeProjectFile(t, project, "switched_test.go", `package calc

import (
	"os"
	"testing"
)

func TestSwitched(t *testing.T) {
	if os.Getenv("GOMU_ACTIVE") != "" {
		t.Fatal("switched")
	}
}
`)

	first := runProject(t, project, &RunOptions{})
	requireOK(t, first)

	if first.engine.executor.Stats().Switched != 0 || !slowRan(t, marker) {
		t.Fatalf("the mutants were not built on their own\n%s", first.output)
	}

	for _, ran := range []bool{true, false} {
		r := runProject(t, project, &RunOptions{})
		requireOK(t, r)

		if got := slowRan(t, marker); got != ran {
			t.Errorf("the tests of the package ran = %v, want %v\n%s", got, ran, r.output)
		}
	}
}

// Tests that passed with flags that leave a test out, or make it pass, have not
// passed without them.
func TestRun_PassingWithOtherFlagsDoesNotCount(t *testing.T) {
	for _, arg := range []string{"-short", "-run=Add|Sub|Slow"} {
		t.Run(arg, func(t *testing.T) {
			// With a survivor, the killers alone do not decide the package.
			project, _ := aloneProject(t, "\nfunc Half(x int) int { return x / 2 }\n")

			writeProjectFile(t, project, "long_test.go", `package calc

import "testing"

func TestLong(t *testing.T) {
	if !testing.Short() {
		t.Fatal("long")
	}
}
`)

			requireOK(t, runProject(t, project, &RunOptions{TestArgs: []string{arg}}))

			if r := runProject(t, project, &RunOptions{}); !errors.Is(r.err, ErrTestsDoNotPass) {
				t.Errorf("err = %v, want ErrTestsDoNotPass\n%s", r.err, r.output)
			}
		})
	}
}

// What a gomu stored with some flags says nothing to another gomu, or with
// other flags.
func TestOptionsKey_CoversGomuAndTestFlags(t *testing.T) {
	seen := map[string]string{optionsKey(&RunOptions{}): "no flags"}

	for _, args := range [][]string{{"-short"}, {"-run", "A"}, {"-run", "B"}, {"-race"}, {"-tags=a"}} {
		key := optionsKey(&RunOptions{TestArgs: args})
		if other, ok := seen[key]; ok {
			t.Errorf("%v has the key of %s", args, other)
		}

		seen[key] = strings.Join(args, " ")

		if !strings.Contains(key, results.ToolVersion()) {
			t.Errorf("%q does not say which gomu it is", key)
		}
	}
}

// Flags that make "go test" run tests whose result it has do so here too.
func TestRun_FlagsThatRerunTestsRunThem(t *testing.T) {
	for _, arg := range []string{"-count=1", "-shuffle=on"} {
		t.Run(arg, func(t *testing.T) {
			project, marker := aloneProject(t, "")

			for _, name := range []string{"first run", "nothing changed"} {
				r := runProject(t, project, &RunOptions{TestArgs: []string{arg}})
				requireOK(t, r)

				if !slowRan(t, marker) {
					t.Errorf("%s: the tests of the package did not run\n%s", name, r.output)
				}
			}
		})
	}
}

// Tests that fail after they passed on the same code, for a reason gomu cannot
// see, are run until they pass again.
func TestRun_FailedTestsAreNotKeptAsPassed(t *testing.T) {
	project, marker := aloneProject(t, "")

	// The syscall package, unlike os, does not log what is asked of it.
	writeProjectFile(t, project, "broken_test.go", `package calc

import (
	"syscall"
	"testing"
)

func TestBroken(t *testing.T) {
	if _, broken := syscall.Getenv("GOMU_TEST_UNSEEN"); broken {
		t.Fatal("broken")
	}
}
`)

	requireOK(t, runProject(t, project, &RunOptions{}))

	t.Setenv("GOMU_TEST_UNSEEN", "1")

	for _, opts := range []*RunOptions{{Fresh: true}, {}} {
		if r := runProject(t, project, opts); !errors.Is(r.err, ErrTestsDoNotPass) {
			t.Errorf("fresh %v: err = %v, want ErrTestsDoNotPass\n%s", opts.Fresh, r.err, r.output)
		}
	}

	if err := os.Unsetenv("GOMU_TEST_UNSEEN"); err != nil {
		t.Fatal(err)
	}

	slowRan(t, marker)

	r := runProject(t, project, &RunOptions{})
	requireOK(t, r)

	if !slowRan(t, marker) {
		t.Errorf("the tests of the package did not run once they could pass again\n%s", r.output)
	}
}

// A package without a test file passed once it built, so it is not run again
// while its inputs are the same.
func TestRun_PackagesWithoutTestsAreNotRunAgain(t *testing.T) {
	project, _ := aloneProject(t, "")
	writeProjectFile(t, project, "tool/tool.go", "package tool\n\n// Sum adds.\nfunc Sum(a, b int) int { return a + b }\n")

	requireOK(t, runProject(t, project, &RunOptions{}))

	again := runProject(t, project, &RunOptions{Verbose: true})
	requireOK(t, again)

	// "go test" and "go test baseline" alike.
	if _, table, ok := strings.Cut(again.output, "Timing ("); !ok || strings.Contains(table, "\n  go test ") {
		t.Errorf("a run with nothing changed ran go test\n%s", again.output)
	}
}

// Mutants that their killers decide alone leave the tests of the package
// unrun, which the next run with nothing to run does.
func TestRun_KillersAloneDoNotCountAsPassedTests(t *testing.T) {
	project, marker := aloneProject(t, "")

	requireOK(t, runProject(t, project, &RunOptions{}))
	slowRan(t, marker)

	writeProjectFile(t, project, "calc.go", aloneSource+"\nvar unused int\n")

	alone := runProject(t, project, &RunOptions{})
	requireOK(t, alone)

	if slowRan(t, marker) {
		t.Fatalf("the killers were not tried alone\n%s", alone.output)
	}

	for _, ran := range []bool{true, false} {
		r := runProject(t, project, &RunOptions{})
		requireOK(t, r)

		if got := slowRan(t, marker); got != ran {
			t.Errorf("the tests of the package ran = %v, want %v\n%s", got, ran, r.output)
		}
	}
}
