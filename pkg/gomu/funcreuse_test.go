package gomu

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// The fixture is a package of functions that the tests reach in different
// ways, so that a change to one of them can be followed to the mutants it
// matters for:
//
//   - CountVerbose, Join, Clamp and Square are each reached by one test;
//   - Abs is reached by TestAbs and, through Dist, by TestDist;
//   - Sign is tested too weakly to kill its mutants, and Unused by no test;
//   - buildSquares runs while the package variable is initialized, before any
//     test, which makes its mutants global;
//   - Point has a method, limit and registry are a package variable and what
//     an init function fills.
const (
	funcModule = "module example.com/flagx\n\ngo 1.22\n"

	funcCount = `package flagx

// CountVerbose counts the -v flags in args.
func CountVerbose(args []string) int {
	n := 0

	for _, a := range args {
		if a == "-v" {
			n++
		}
	}

	return n
}
`

	funcJoin = `package flagx

func Join(parts []string, sep string) string {
	out := ""

	for i, p := range parts {
		if i > 0 {
			out += sep
		}

		out += p
	}

	return out
}

func Clamp(x, lo, hi int) int {
	if x < lo {
		return lo
	}

	if x > hi {
		return hi
	}

	return x
}
`

	funcDist = `package flagx

func Abs(x int) int {
	if x < 0 {
		return -x
	}

	return x
}

func Dist(a, b int) int {
	return Abs(a - b)
}

func Sign(x int) int {
	if x > 0 {
		return 1
	}

	if x < 0 {
		return -1
	}

	return 0
}

func Unused(x int) int {
	return x * 2
}
`

	funcTable = `package flagx

var squares = buildSquares()

func buildSquares() [5]int {
	var t [5]int

	for i := 0; i < 5; i++ {
		t[i] = i * i
	}

	return t
}

func Square(i int) int {
	return squares[i]
}
`

	funcPoint = `package flagx

type Point struct{ X, Y int }

func (p Point) Add(q Point) Point {
	return Point{p.X + q.X, p.Y + q.Y}
}

var limit = 10

func Cap(x int) int {
	if x > limit {
		return limit
	}

	return x
}

var registry = map[string]int{}

func init() {
	registry["a"] = 1
}

func Lookup(k string) int {
	return registry[k]
}
`

	funcTests = `package flagx

import "testing"

func expect(t *testing.T, got, want int) {
	t.Helper()

	if got != want {
		t.Fatalf("got %d, want %d", got, want)
	}
}

func TestCountVerbose(t *testing.T) {
	expect(t, CountVerbose([]string{"-v", "x", "-v"}), 2)
}

func TestJoin(t *testing.T) {
	if got := Join([]string{"a", "b", "c"}, "-"); got != "a-b-c" {
		t.Fatalf("Join = %q", got)
	}
}

func TestClamp(t *testing.T) {
	expect(t, Clamp(5, 1, 3), 3)
	expect(t, Clamp(-1, 1, 3), 1)
	expect(t, Clamp(2, 1, 3), 2)
}

func TestAbs(t *testing.T) {
	expect(t, Abs(-3), 3)
	expect(t, Abs(4), 4)
}

func TestDist(t *testing.T) {
	expect(t, Dist(5, 2), 3)
	expect(t, Dist(2, 5), 3)
}

func TestSign(t *testing.T) {
	expect(t, Sign(5), 1)
}

func TestSquare(t *testing.T) {
	expect(t, Square(3), 9)
}

func TestPoint(t *testing.T) {
	if got := (Point{1, 2}).Add(Point{3, 4}); got != (Point{4, 6}) {
		t.Fatalf("Add = %v", got)
	}
}

func TestCap(t *testing.T) {
	expect(t, Cap(20), 10)
	expect(t, Cap(3), 3)
}

func TestLookup(t *testing.T) {
	expect(t, Lookup("a"), 1)
}
`
)

// funcProject writes the fixture as a module.
func funcProject(t *testing.T) string {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		"go.mod":        funcModule,
		"count.go":      funcCount,
		"join.go":       funcJoin,
		"dist.go":       funcDist,
		"table.go":      funcTable,
		"point.go":      funcPoint,
		"flagx_test.go": funcTests,
	} {
		writeProjectFile(t, root, name, content)
	}

	return root
}

// copyProject returns a copy of the module in src, results included, so that
// several changes can be tried against the same earlier run.
func copyProject(t *testing.T, src string) string {
	t.Helper()

	dst, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk %s: %w", path, err)
		}

		rel, _ := filepath.Rel(src, path)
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
		t.Fatal(err)
	}

	return dst
}

// editFile replaces old by new in the file name of the module in root.
func editFile(t *testing.T, root, name, old, replacement string) {
	t.Helper()

	path := filepath.Join(root, name)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(data), old) {
		t.Fatalf("%s has no %q", name, old)
	}

	writeProjectFile(t, root, name, strings.Replace(string(data), old, replacement, 1))
}

// rerun returns, per function, how many of its mutants the run did not take
// over from the earlier one and how many it has.
func rerun(r reuseRun) map[string][2]int {
	out := make(map[string][2]int)

	for _, res := range r.summary.Results {
		c := out[res.Mutant.Function]
		c[1]++

		if !res.Reused {
			c[0]++
		}

		out[res.Mutant.Function] = c
	}

	return out
}

// total returns how many mutants ran again.
func total(counts map[string][2]int) int {
	n := 0
	for _, c := range counts {
		n += c[0]
	}

	return n
}

// requireNothingRerun fails unless every mutant of the run was taken over from
// the earlier one and no test binary was built.
func requireNothingRerun(t *testing.T, r reuseRun) {
	t.Helper()

	requireOK(t, r)

	if counts := rerun(r); total(counts) != 0 {
		t.Errorf("mutants ran again (function: ran/all): %v; want none", counts)
	}

	if n := r.executed(); n != 0 {
		t.Errorf("%d mutants were executed, want none", n)
	}

	if n := r.engine.executor.Stats().Builds; n != 0 {
		t.Errorf("%d test binaries were built, want none", n)
	}
}

// requireEverythingRerun fails if any mutant was taken over.
func requireEverythingRerun(t *testing.T, r reuseRun) {
	t.Helper()

	requireOK(t, r)

	if counts := rerun(r); total(counts) != len(r.summary.Results) {
		t.Errorf("not every mutant ran again (function: ran/all): %v", counts)
	}
}

// requireRerun fails unless some mutant of each function in again ran again and
// no mutant of any function in kept did.
func requireRerun(t *testing.T, r reuseRun, again, kept []string) {
	t.Helper()

	requireOK(t, r)

	counts := rerun(r)

	for _, fn := range again {
		if counts[fn][1] == 0 || counts[fn][0] == 0 {
			t.Errorf("no mutant of %q ran again (function: ran/all): %v", fn, counts)
		}
	}

	for _, fn := range kept {
		if counts[fn][1] == 0 {
			t.Fatalf("the fixture has no mutant of %q", fn)
		}

		if counts[fn][0] != 0 {
			t.Errorf("%d of %d mutants of %q ran again, want none (function: ran/all): %v", counts[fn][0], counts[fn][1], fn, counts)
		}
	}
}

// requireFollowsTests fails unless the mutants that the tests in changed were
// the ones to judge in the first run, and only those among the mutants that were
// judged by selected tests, ran again in the second: a mutant judged by a test
// that enters a changed function has to run again, and one that none of them
// judged has nothing to do with it. When the change is to a test, a mutant that
// no test failed on is run again anyway, as the changed test might fail on it.
func requireFollowsTests(t *testing.T, first, second reuseRun, changed []string, testChanged bool) {
	t.Helper()

	covered := make(map[string][]string, len(first.summary.Results))
	was := statuses(first.summary.Results)

	for _, res := range first.summary.Results {
		covered[res.Mutant.ID] = res.CoveredBy
	}

	checked := 0

	for _, res := range second.summary.Results {
		tests := covered[res.Mutant.ID]
		if len(tests) == 0 {
			continue
		}

		checked++

		touched := slices.ContainsFunc(tests, func(name string) bool { return slices.Contains(changed, name) })
		if testChanged && (was[res.Mutant.ID] == mutation.StatusSurvived || was[res.Mutant.ID] == mutation.StatusNotCovered) {
			touched = true
		}

		switch {
		case touched && res.Reused:
			t.Errorf("%s (%s) was judged by %v, one of which enters a changed function, and was reused", res.Mutant.ID, res.Mutant.Function, tests)
		case !touched && !res.Reused:
			t.Errorf("%s (%s) was judged by %v, none of which enters a changed function, and ran again", res.Mutant.ID, res.Mutant.Function, tests)
		}
	}

	if checked == 0 {
		t.Fatal("no mutant was judged by selected tests")
	}
}

// sameStatuses fails if the run decided a mutant differently from the other.
func sameStatuses(t *testing.T, got, want reuseRun) {
	t.Helper()

	g, w := statuses(got.summary.Results), statuses(want.summary.Results)
	if len(g) != len(w) {
		t.Fatalf("%d results, want %d", len(g), len(w))
	}

	for id, status := range w {
		if g[id] != status {
			t.Errorf("mutant %s: %s, but %s when everything runs again", id, g[id], status)
		}
	}
}

// TestRun_ReuseFollowsFunctions runs the fixture once and then makes changes to
// copies of it, each of which says which mutants have to run again. The cases
// that only ask that are planned; the others run.
func TestRun_ReuseFollowsFunctions(t *testing.T) {
	base := funcProject(t)

	first := runProject(t, base, &RunOptions{})
	requireOK(t, first)

	have := map[mutation.Status]int{}
	for _, res := range first.summary.Results {
		have[res.Status]++
	}

	for _, s := range []mutation.Status{mutation.StatusKilled, mutation.StatusSurvived, mutation.StatusNotCovered, mutation.StatusNotViable} {
		if have[s] == 0 {
			t.Fatalf("the fixture has no %s mutant: %v", s, have)
		}
	}

	t.Run("an uncalled function reruns nothing", func(t *testing.T) {
		project := copyProject(t, base)

		editFile(t, project, "count.go", "// CountVerbose counts", "func Spare() {}\n\n// CountVerbose counts")

		requireNothingRerun(t, runProject(t, project, &RunOptions{}))
	})

	t.Run("an uncalled function with a body only runs its own mutants", func(t *testing.T) {
		project := copyProject(t, base)

		editFile(t, project, "count.go", "// CountVerbose counts", "func Spare(x int) int {\n\treturn x + 1\n}\n\n// CountVerbose counts")

		second := planProject(t, project)
		requireOK(t, second)

		counts := rerun(second)
		for fn, c := range counts {
			if fn == "Spare" && c[0] != c[1] {
				t.Errorf("%d of %d mutants of Spare were reused; it is new", c[1]-c[0], c[1])
			}

			if fn != "Spare" && c[0] != 0 {
				t.Errorf("%d mutants of %q ran again, want none (function: ran/all): %v", c[0], fn, counts)
			}
		}

		if counts["Spare"][1] == 0 {
			t.Fatal("Spare has no mutant")
		}
	})

	t.Run("a comment reruns nothing", func(t *testing.T) {
		project := copyProject(t, base)

		editFile(t, project, "join.go", "\tout := \"\"\n", "\t// Start empty.\n\tout := \"\" // the result\n")
		editFile(t, project, "dist.go", "func Abs(x int) int {", "// Abs is the absolute value of x.\n//\n// It is not defined for the smallest int.\nfunc Abs(x int) int {")
		editFile(t, project, "flagx_test.go", "func TestJoin(", "/* Join is checked once. */\nfunc TestJoin(")

		requireNothingRerun(t, runProject(t, project, &RunOptions{}))
	})

	t.Run("formatting reruns nothing", func(t *testing.T) {
		project := copyProject(t, base)

		editFile(t, project, "count.go", "\tn := 0\n\n\tfor", "\tn := 0\n\tfor")

		requireNothingRerun(t, runProject(t, project, &RunOptions{}))
	})

	// What a change to Abs reaches: Abs itself, Dist, which TestDist runs it
	// through, and the mutants that every test runs (the code that sets the
	// package up, and what is built on its own and so judged by all tests).
	t.Run("a changed function reruns the mutants whose tests enter it", func(t *testing.T) {
		project := copyProject(t, base)

		editFile(t, project, "dist.go", "\t\treturn -x\n", "\t\treturn 0 - x\n")

		second := runProject(t, project, &RunOptions{})
		requireRerun(t, second, []string{"Abs", "Dist", "buildSquares", "init", ""}, nil)
		requireFollowsTests(t, first, second, []string{"TestAbs", "TestDist"}, false)

		fresh := runProject(t, project, &RunOptions{Fresh: true})
		requireOK(t, fresh)
		sameStatuses(t, second, fresh)
	})

	t.Run("a changed test reruns the mutants it runs", func(t *testing.T) {
		project := copyProject(t, base)

		editFile(t, project, "flagx_test.go", "expect(t, Clamp(2, 1, 3), 2)", "expect(t, Clamp(3, 1, 3), 3)")

		second := runProject(t, project, &RunOptions{})
		requireRerun(t, second, []string{"Clamp", "buildSquares", "init"}, nil)
		requireFollowsTests(t, first, second, []string{"TestClamp"}, true)

		fresh := runProject(t, project, &RunOptions{Fresh: true})
		requireOK(t, fresh)
		sameStatuses(t, second, fresh)
	})

	t.Run("a package variable changed reruns the package", func(t *testing.T) {
		project := copyProject(t, base)

		editFile(t, project, "point.go", "var limit = 10", "var limit = 5 + 5")

		requireEverythingRerun(t, runProject(t, project, &RunOptions{}))
	})

	for name, change := range map[string]func(t *testing.T, project string){
		"a method added to a type": func(t *testing.T, project string) {
			editFile(t, project, "point.go", "var limit = 10", "func (p Point) Neg() Point {\n\treturn Point{-p.X, -p.Y}\n}\n\nvar limit = 10")
		},
		"an init function changed": func(t *testing.T, project string) {
			editFile(t, project, "point.go", "registry[\"a\"] = 1", "registry[\"a\"] = 1\n\tregistry[\"b\"] = 2")
		},
		"a type changed": func(t *testing.T, project string) {
			editFile(t, project, "point.go", "type Point struct{ X, Y int }", "type Point struct{ X, Y int `json:\"x\"` }")
		},
	} {
		t.Run(name+" reruns the package", func(t *testing.T) {
			project := copyProject(t, base)

			change(t, project)

			requireEverythingRerun(t, planProject(t, project))
		})
	}

	t.Run("a new test reruns survivors and uncovered mutants, and keeps the killed", func(t *testing.T) {
		project := copyProject(t, base)

		writeProjectFile(t, project, "more_test.go", "package flagx\n\nimport \"testing\"\n\nfunc TestMore(t *testing.T) {\n\texpect(t, Sign(-5), -1)\n}\n")

		second := runProject(t, project, &RunOptions{})
		requireOK(t, second)

		was := statuses(first.summary.Results)

		for _, res := range second.summary.Results {
			switch was[res.Mutant.ID] {
			case mutation.StatusKilled, mutation.StatusTimedOut, mutation.StatusNotViable:
				if !res.Reused {
					t.Errorf("%s (%s) was %s and ran again", res.Mutant.ID, res.Mutant.Function, was[res.Mutant.ID])
				}
			case mutation.StatusSurvived, mutation.StatusNotCovered:
				if res.Reused {
					t.Errorf("%s (%s) was %s and was reused although a test was added", res.Mutant.ID, res.Mutant.Function, was[res.Mutant.ID])
				}
			}
		}

		fresh := runProject(t, project, &RunOptions{Fresh: true})
		requireOK(t, fresh)
		sameStatuses(t, second, fresh)
	})

	// The mutants of buildSquares run before any test starts, so every test
	// judges them, and Sign is entered by TestSign: a change to Sign is a change
	// to what decided them.
	t.Run("a mutant that runs while the package is set up depends on what the tests enter", func(t *testing.T) {
		project := copyProject(t, base)

		editFile(t, project, "dist.go", "\t\treturn 1\n", "\t\treturn 2 - 1\n")

		second := planProject(t, project)
		requireRerun(t, second, []string{"Sign", "buildSquares", "init", ""}, nil)
		requireFollowsTests(t, first, second, []string{"TestSign"}, false)
	})
}
