package execution

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/execution/internal/verdicts"
	"github.com/sivchari/gomu/internal/mutation"
)

// goWrapper puts a "go" in front of PATH that logs its arguments and runs the
// real one. It returns the log's path.
func goWrapper(t *testing.T) string {
	t.Helper()

	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}

	dir := t.TempDir()
	log := filepath.Join(dir, "go.log")
	script := "#!/bin/sh\necho \"$@\" >> \"$GOMU_TEST_GOLOG\"\nexec \"$GOMU_TEST_REALGO\" \"$@\"\n"

	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GOMU_TEST_GOLOG", log)
	t.Setenv("GOMU_TEST_REALGO", realGo)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	return log
}

// goCalls returns how many logged go commands began with each subcommand.
func goCalls(t *testing.T, log string) (testC, testRun, other int) {
	t.Helper()

	data, err := os.ReadFile(log)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, 0
		}

		t.Fatal(err)
	}

	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		switch {
		case strings.HasPrefix(line, "test -c "):
			testC++
		case strings.HasPrefix(line, "test "):
			testRun++
		case line != "":
			other++
		}
	}

	return testC, testRun, other
}

func TestSchemata_MatchesOverlay_Statements(t *testing.T) {
	matchOverlay(t, "statements")
}

func TestSchemata_MatchesOverlay_Operators(t *testing.T) {
	matchOverlay(t, "operators")
}

func TestSchemata_MatchesOverlay_Loops(t *testing.T) {
	matchOverlay(t, "loops")
}

func TestSchemata_MatchesOverlay_Conditions(t *testing.T) {
	matchOverlay(t, "conditions")
}

// TestSchemata_OverlayPartsCoverTheFixture checks that every package of the
// fixture is compared by exactly one part and every switched kind by some part.
func TestSchemata_OverlayPartsCoverTheFixture(t *testing.T) {
	entries, err := os.ReadDir(testdata.DiffDir())
	if err != nil {
		t.Fatal(err)
	}

	var packages, compared, types []string

	for _, e := range entries {
		if e.IsDir() {
			packages = append(packages, e.Name())
		}
	}

	fallsBack := false

	for _, part := range verdicts.Parts {
		compared = append(compared, part.Packages...)
		types = append(types, part.Types...)
		fallsBack = fallsBack || part.FallsBack
	}

	if !fallsBack {
		t.Error("no part requires a mutant that is built on its own")
	}

	if !sameSet(compared, packages) {
		t.Errorf("the parts compare the packages %v, the fixture has %v", compared, packages)
	}

	for _, typ := range verdicts.SwitchedTypes {
		if !slices.Contains(types, typ) {
			t.Errorf("no part requires a switched %s mutant", typ)
		}
	}
}

// matchOverlay runs every mutant of the part with the schemata engine: every
// mutant it decides must get the status the overlay engine gives it, which
// the package overlayverdicts checks against the same file. It also counts the builds.
func matchOverlay(t *testing.T, name string) {
	t.Helper()

	part := verdicts.Parts[name]
	c := testdata.Diff(t, name)
	mutants := c.Mutants
	want := c.Verdicts(t)

	log := goWrapper(t)

	got, schemata := runSchemata(t, c)

	stats := schemata.Stats()
	testC, testRun, _ := goCalls(t, log)

	// One go test -c per package that has mutants, however many mutants it has,
	// and one per mutant that could not be switched, whose binary runs in a
	// copy of the module.
	packages := map[string]bool{}
	for _, m := range mutants {
		packages[filepath.Dir(m.FilePath)] = true
	}

	if want := len(packages) + stats.Overlaid; testC != want || stats.Builds != len(packages) {
		t.Errorf("go test -c ran %d times (stats: %d builds), want %d: once for each of %d packages and %d mutants built on their own",
			testC, stats.Builds, want, len(packages), stats.Overlaid)
	}

	// go test runs only as the baseline that precedes the mutants built on
	// their own.
	withOverlaid := map[string]bool{}

	for i, m := range mutants {
		if got[i].Engine == string(ModeOverlay) {
			withOverlaid[filepath.Dir(m.FilePath)] = true
		}
	}

	if testRun != len(withOverlaid) {
		t.Errorf("go test ran %d times, want a baseline for each of %d packages", testRun, len(withOverlaid))
	}

	switchedByType := map[string]int{}
	statuses := map[mutation.Status]int{}
	notViable := 0

	for i, m := range mutants {
		// A mutant that does not compile on its own is NOT_VIABLE whichever
		// way the package is built, even where a switch around the removed
		// code would compile.
		if (got[i].Status == mutation.StatusNotViable) != (want[i] == mutation.StatusNotViable) {
			t.Errorf("%s:%d:%d %s (%s): schemata %s, overlay %s", filepath.Base(m.FilePath), m.Line, m.Column, m.Description, m.Type, got[i].Status, want[i])
		}

		if want[i] == mutation.StatusNotViable {
			notViable++
		}

		if got[i].Engine != string(ModeSchemata) {
			continue
		}

		switchedByType[m.Type]++
		statuses[got[i].Status]++

		// A mutant no test runs is not run, and the overlay lets it survive.
		if !sameVerdict(got[i].Status, want[i]) {
			t.Errorf("%s:%d:%d %s (%s): schemata %s, overlay %s\nschemata output: %s",
				filepath.Base(m.FilePath), m.Line, m.Column, m.Description, m.Type,
				got[i].Status, want[i], got[i].Output)
		}
	}

	if stats.Switched != len(slices.DeleteFunc(slices.Clone(got), func(r mutation.Result) bool { return r.Engine != string(ModeSchemata) })) {
		t.Errorf("stats count %d switched mutants, results carry a different number", stats.Switched)
	}

	t.Logf("%d mutants: %d switched at run time, %d built on their own, in %d packages (%d builds)",
		len(mutants), stats.Switched, stats.Overlaid, stats.Packages, stats.Builds)
	t.Logf("switched by type: %v; statuses of switched mutants: %v", switchedByType, statuses)

	for _, typ := range part.Types {
		if switchedByType[typ] == 0 {
			t.Errorf("no %s mutant was switched at run time", typ)
		}
	}

	if statuses[mutation.StatusKilled] == 0 || undetected(statuses) == 0 {
		t.Errorf("the fixture should both kill and let survive switched mutants: %v", statuses)
	}

	if notViable == 0 {
		t.Error("the fixture should have mutants that do not compile on their own")
	}

	for _, f := range stats.Fallbacks {
		if f.Reason == "" {
			t.Errorf("%s:%d: a mutant is built on its own and nobody says why", filepath.Base(f.Mutant.FilePath), f.Mutant.Line)
		}
	}

	t.Logf("built on their own: %v", fallbackReasons(stats.Fallbacks))

	if part.FallsBack && stats.Overlaid == 0 {
		t.Error("the fixture has constant expressions and loop posts; some mutants must fall back")
	}
}

// sameVerdict reports whether the two engines agree on a mutant. A mutant no
// test runs is not run, and the overlay lets it survive.
func sameVerdict(got, want mutation.Status) bool {
	return got == want || (got == mutation.StatusNotCovered && want == mutation.StatusSurvived)
}

// undetected counts the mutants the tests let through.
func undetected(statuses map[mutation.Status]int) int {
	return statuses[mutation.StatusSurvived] + statuses[mutation.StatusNotCovered]
}

// fallbackReasons counts the mutants built on their own by the reason.
func fallbackReasons(fallbacks []Fallback) map[string]int {
	counts := map[string]int{}

	for _, f := range fallbacks {
		counts[f.Reason]++
	}

	return counts
}
