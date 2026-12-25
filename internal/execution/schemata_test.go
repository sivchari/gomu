package execution

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// copyTree copies the fixture module src into a fresh temporary directory and
// returns it with symlinks resolved, so paths match what the go tool reports.
func copyTree(t *testing.T, src string) string {
	t.Helper()

	dst := t.TempDir()

	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(src, path)
		if err != nil {
			return fmt.Errorf("rel %s: %w", path, err)
		}

		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}

		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		t.Fatalf("copy %s: %v", src, err)
	}

	resolved, err := filepath.EvalSymlinks(dst)
	if err != nil {
		t.Fatal(err)
	}

	return resolved
}

// fixtureMutants generates the mutants of every production file under dir.
func fixtureMutants(t *testing.T, dir string, bc *analysis.BuildContext) []mutation.Mutant {
	t.Helper()

	gen, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	gen.SetBuildContext(bc)

	var files []string

	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	sort.Strings(files)

	var mutants []mutation.Mutant

	for _, file := range files {
		generated, err := gen.GenerateMutants(file)
		if err != nil {
			t.Fatalf("GenerateMutants(%s): %v", file, err)
		}

		mutants = append(mutants, generated...)
	}

	return mutants
}

// switchedTypes are the kinds of mutant that can be switched at run time.
var switchedTypes = []string{
	"arithmetic_binary", "arithmetic_assign", "arithmetic_incdec", "bitwise_binary",
	"conditional_binary", "logical_binary", "logical_not_removal", "invert_negatives",
	"remove_self_assignments", "branch_condition", "loop_condition", "break_continue", "error_nilify",
	"empty_block", "statement_removal", "expression_removal", "assignment_removal",
	"switch_case_body_removal", "string_literal", "boundary_value", "return_zero_value", "return_bool_literal",
}

// thinOut keeps every mutant of the kinds that can be switched at run time,
// except that only every third mutant that shifts an integer literal is kept:
// there are many, and each is also built on its own to compare. Of the other
// kinds, the first keep are kept.
func thinOut(mutants []mutation.Mutant, keep int) []mutation.Mutant {
	var (
		out        []mutation.Mutant
		boundaries int
	)

	for _, m := range mutants {
		switch {
		case m.Type == "boundary_value":
			if boundaries%3 == 0 {
				out = append(out, m)
			}

			boundaries++
		case slices.Contains(switchedTypes, m.Type):
			out = append(out, m)
		case keep > 0:
			out = append(out, m)
			keep--
		}
	}

	return out
}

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

// overlayPart is the part of testdata/diff that one test compares: some of its
// packages, several so that one run still has more than one package to build,
// and what must come out of them.
type overlayPart struct {
	packages []string
	// types are the kinds that must have a mutant switched at run time.
	types []string
	// fallsBack is set where some mutants must be built on their own.
	fallsBack bool
}

// overlayParts divide testdata/diff. Each is compared by a test of its own, so
// that gomu selects and fails them one by one; TestSchemata_OverlayPartsCoverTheFixture
// checks that together they leave nothing out.
var overlayParts = map[string]overlayPart{
	"statements": {
		packages: []string{"app", "stmts"},
		types: []string{
			"arithmetic_assign", "arithmetic_binary", "arithmetic_incdec", "assignment_removal",
			"boundary_value", "branch_condition", "conditional_binary", "empty_block",
			"expression_removal", "invert_negatives", "loop_condition", "remove_self_assignments",
			"return_bool_literal", "return_zero_value", "statement_removal", "string_literal",
			"switch_case_body_removal",
		},
		fallsBack: true,
	},
	"operators": {
		packages: []string{"calc", "gen", "notest"},
		types: []string{
			"arithmetic_assign", "arithmetic_binary", "arithmetic_incdec", "assignment_removal",
			"bitwise_binary", "boundary_value", "branch_condition", "break_continue",
			"conditional_binary", "empty_block", "invert_negatives", "logical_binary",
			"loop_condition", "remove_self_assignments", "statement_removal", "string_literal",
		},
		fallsBack: true,
	},
	"loops": {
		packages: []string{"loops", "multi"},
		types: []string{
			"arithmetic_assign", "arithmetic_binary", "arithmetic_incdec", "assignment_removal",
			"boundary_value", "branch_condition", "break_continue", "conditional_binary",
			"empty_block", "expression_removal", "loop_condition", "remove_self_assignments",
			"statement_removal",
		},
	},
	"conditions": {
		packages: []string{"cases", "consts", "logic"},
		types: []string{
			"arithmetic_assign", "arithmetic_binary", "arithmetic_incdec", "assignment_removal",
			"bitwise_binary", "boundary_value", "branch_condition", "break_continue",
			"conditional_binary", "empty_block", "error_nilify", "invert_negatives",
			"logical_binary", "logical_not_removal", "loop_condition", "remove_self_assignments",
			"return_bool_literal", "return_zero_value", "statement_removal", "string_literal",
			"switch_case_body_removal",
		},
		fallsBack: true,
	},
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

func TestOverlay_Statements(t *testing.T) {
	checkOverlay(t, diffRun(t, "statements"))
}

func TestOverlay_Operators(t *testing.T) {
	checkOverlay(t, diffRun(t, "operators"))
}

func TestOverlay_Loops(t *testing.T) {
	checkOverlay(t, diffRun(t, "loops"))
}

func TestOverlay_Conditions(t *testing.T) {
	checkOverlay(t, diffRun(t, "conditions"))
}

// TestSchemata_OverlayPartsCoverTheFixture checks that every package of the
// fixture is compared by exactly one part and every switched kind by some part.
func TestSchemata_OverlayPartsCoverTheFixture(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("testdata", "diff"))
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

	for _, part := range overlayParts {
		compared = append(compared, part.packages...)
		types = append(types, part.types...)
		fallsBack = fallsBack || part.fallsBack
	}

	if !fallsBack {
		t.Error("no part requires a mutant that is built on its own")
	}

	if !sameSet(compared, packages) {
		t.Errorf("the parts compare the packages %v, the fixture has %v", compared, packages)
	}

	for _, typ := range switchedTypes {
		if !slices.Contains(types, typ) {
			t.Errorf("no part requires a switched %s mutant", typ)
		}
	}
}

// diffRun returns the run of one part of testdata/diff, on a fresh copy of it.
func diffRun(t *testing.T, name string) comparedRun {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	if runtime.GOOS == "windows" {
		t.Skip("the go wrapper is a shell script")
	}

	// A GOMU_ACTIVE left by an outer gomu run must reach nothing.
	t.Setenv("GOMU_ACTIVE", "outer:1")

	dir := copyTree(t, filepath.Join("testdata", "diff"))

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	mutants := fixtureMutants(t, dir, bc)
	if len(mutants) == 0 {
		t.Fatal("the fixture produced no mutants")
	}

	// Every mutator can be switched at run time; the few that are not in
	// switchedTypes show that mutants built on their own share a package with
	// switched ones. The whole fixture is thinned before the part is taken, so
	// that the parts together keep what one run of the fixture would.
	part := overlayParts[name]
	mutants = slices.DeleteFunc(thinOut(mutants, 12), func(m mutation.Mutant) bool {
		return !slices.Contains(part.packages, filepath.Base(filepath.Dir(m.FilePath)))
	})

	return comparedRun{name: "diff_" + name, dir: dir, bc: bc, mutants: mutants, workers: 4, timeout: 30}
}

// matchOverlay runs every mutant of the part with the schemata engine: every
// mutant it decides must get the status the overlay engine gives it, which
// TestOverlay_ checks against the same file. It also counts the builds.
func matchOverlay(t *testing.T, name string) {
	t.Helper()

	part := overlayParts[name]
	c := diffRun(t, name)
	mutants := c.mutants
	want := c.verdicts(t)

	log := goWrapper(t)

	schemata := c.engine(t, ModeSchemata)
	got := c.run(t, schemata)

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

	for _, typ := range part.types {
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

	if part.fallsBack && stats.Overlaid == 0 {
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
