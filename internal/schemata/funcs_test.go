package schemata

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// buildTracked is buildPlan with the entry into functions recorded, test files
// included.
func buildTracked(t *testing.T, files map[string]string) (string, *Plan) {
	t.Helper()

	pkg, dir, inputs := loadPackage(t, files)

	var tests []string

	for name := range files {
		if strings.HasSuffix(name, "_test.go") {
			tests = append(tests, filepath.Join(dir, name))
		}
	}

	plan, err := Build(pkg, inputs, WithFunctions(tests))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	return dir, plan
}

// funcKey returns the key under which the plan records the function name.
func funcKey(t *testing.T, plan *Plan, name string) int {
	t.Helper()

	i := slices.Index(plan.Funcs, name)
	if i < 0 {
		t.Fatalf("the plan records no function %q: %v", name, plan.Funcs)
	}

	return plan.FuncFirst + i
}

const funcsSrc = `package m

import "sort"

var table = func() []int { return []int{3, 1, 2} }()

func init() { sort.Ints(table) }

//go:nosplit
func fast(x int) int { return x }

type T struct{ n int }

func (t *T) Inc() { t.n++ }

func Apply(f func(int) int, x int) int { return f(x) }

func Double(x int) int {
	return Apply(func(y int) int { return y * 2 }, x)
}

func Unused() int { return 1 }
`

const funcsTest = `package m

import "testing"

func helper(t *testing.T) { t.Helper() }

func TestDouble(t *testing.T) {
	helper(t)

	if Double(2) != 4 || fast(1) != 1 {
		t.Fatal("Double")
	}
}

func TestInc(t *testing.T) {
	var v T

	v.Inc()
}
`

const funcsXTest = `package m_test

import (
	"testing"

	"example.com/m"
)

func TestExternal(t *testing.T) { _ = m.Double(1) }
`

func TestBuild_NamesTheFunctionsItRecords(t *testing.T) {
	t.Parallel()

	_, plan := buildTracked(t, map[string]string{"a.go": funcsSrc, "a_test.go": funcsTest, "x_test.go": funcsXTest})

	for _, want := range []string{"Apply", "Double", "Unused", "T.Inc", "helper", "TestDouble", "TestInc", "xtest:TestExternal"} {
		if !slices.Contains(plan.Funcs, want) {
			t.Errorf("%s is not recorded: %v", want, plan.Funcs)
		}
	}

	for _, not := range []string{"init", "fast", "_"} {
		if slices.Contains(plan.Funcs, not) {
			t.Errorf("%s is recorded, but has no key of its own", not)
		}
	}

	if len(plan.Funcs) != len(slices.Compact(slices.Sorted(slices.Values(plan.Funcs)))) {
		t.Errorf("a function is listed twice: %v", plan.Funcs)
	}

	if plan.FuncFirst != plan.IDs+1 {
		t.Errorf("FuncFirst = %d, want the key after the %d mutant IDs", plan.FuncFirst, plan.IDs)
	}
}

func TestBuild_WithoutFunctionsRecordsNone(t *testing.T) {
	t.Parallel()

	_, dir, _, plan := buildPlan(t, map[string]string{"a.go": funcsSrc, "a_test.go": funcsTest})

	if len(plan.Funcs) != 0 {
		t.Errorf("functions are recorded without being asked: %v", plan.Funcs)
	}

	for path, content := range plan.Files {
		if strings.HasSuffix(path, "_test.go") || bytes.Contains(content, []byte(".Fn(")) {
			t.Errorf("%s was rewritten for functions nobody asked for", path)
		}
	}

	_ = dir
}

func TestBuild_KeepsLinesWhenItRecordsFunctions(t *testing.T) {
	t.Parallel()

	dir, plan := buildTracked(t, map[string]string{"a.go": funcsSrc, "a_test.go": funcsTest})

	for name, original := range map[string]string{"a.go": funcsSrc, "a_test.go": funcsTest} {
		out := string(plan.Files[filepath.Join(dir, name)])
		if out == "" {
			t.Fatalf("%s was not rewritten", name)
		}

		if got, want := strings.Count(out, "\n"), strings.Count(original, "\n"); got != want {
			t.Errorf("%s has %d lines, want the %d of the original", name, got, want)
		}

		if !strings.Contains(out, "gomuRT.Fn(") {
			t.Errorf("%s records no function:\n%s", name, out)
		}
	}
}

func TestBuild_RecordsTheFunctionsEachTestEnters(t *testing.T) {
	t.Parallel()

	dir, plan := buildTracked(t, map[string]string{"a.go": funcsSrc, "a_test.go": funcsTest, "x_test.go": funcsXTest})
	install(t, plan)

	bin := compileTests(t, dir)

	got, err := recordRun(t, plan, bin, dir, "^TestDouble$")
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"Double", "Apply", "TestDouble", "helper"} {
		if !got.Units[funcKey(t, plan, name)]["TestDouble"] {
			t.Errorf("TestDouble enters %s: %v", name, got.Units[funcKey(t, plan, name)])
		}
	}

	for _, name := range []string{"Unused", "T.Inc", "TestInc", "xtest:TestExternal"} {
		if got.Passed(funcKey(t, plan, name)) {
			t.Errorf("TestDouble does not enter %s", name)
		}
	}

	// The function literal inside Double is part of Double, and the one that
	// sets the package variable up is nobody's.
	if got.Count[funcKey(t, plan, "Double")] < 1 {
		t.Error("Double is not counted")
	}

	got, err = recordRun(t, plan, bin, dir, "^TestInc$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Units[funcKey(t, plan, "T.Inc")]["TestInc"] || got.Passed(funcKey(t, plan, "Double")) {
		t.Errorf("TestInc: %v", got.Units)
	}

	got, err = recordRun(t, plan, bin, dir, "^TestExternal$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Units[funcKey(t, plan, "xtest:TestExternal")]["TestExternal"] || !got.Units[funcKey(t, plan, "Double")]["TestExternal"] {
		t.Errorf("TestExternal: %v", got.Units)
	}
}

func TestBuild_FunctionsInOneProcessAreCreditedToTheirTests(t *testing.T) {
	t.Parallel()

	dir, plan := buildTracked(t, map[string]string{"a.go": funcsSrc, "a_test.go": funcsTest})
	install(t, plan)

	bin := compileTests(t, dir)

	got, err := recordRun(t, plan, bin, dir, "^(TestDouble|TestInc)$")
	if err != nil {
		t.Fatal(err)
	}

	double, inc := funcKey(t, plan, "Double"), funcKey(t, plan, "T.Inc")

	if !got.Units[double]["TestDouble"] || len(got.Units[double]) != 1 {
		t.Errorf("Double is entered by TestDouble only: %v", got.Units[double])
	}

	if !got.Units[inc]["TestInc"] || len(got.Units[inc]) != 1 {
		t.Errorf("T.Inc is entered by TestInc only: %v", got.Units[inc])
	}
}

func TestBuild_GivesUpOnFunctionsWhenATestFileCannotBeRewritten(t *testing.T) {
	t.Parallel()

	pkg, dir, inputs := loadPackage(t, map[string]string{"a.go": funcsSrc, "a_test.go": funcsTest})

	plan, err := Build(pkg, inputs, WithFunctions([]string{filepath.Join(dir, "a_test.go"), filepath.Join(dir, "missing_test.go")}))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if len(plan.Funcs) != 0 || plan.FuncFirst != 0 {
		t.Errorf("functions are recorded for some files only: %v", plan.Funcs)
	}

	if !strings.Contains(plan.Untracked, "cannot read the test file") {
		t.Errorf("the plan does not say why: %q", plan.Untracked)
	}

	for path, content := range plan.Files {
		if strings.HasSuffix(path, "_test.go") || bytes.Contains(content, []byte(".Fn(")) {
			t.Errorf("%s still records functions", path)
		}
	}

	install(t, plan)
	compileTests(t, dir)
}

// TestBuild_RecordsTheFunctionsOfAFileItCannotSwitch checks that a file that
// is constrained by a // +build line only, in a module that predates generics,
// does not stop the functions of the package from being recorded, its own
// included.
func TestBuild_RecordsTheFunctionsOfAFileItCannotSwitch(t *testing.T) {
	t.Parallel()

	dir, plan := buildTracked(t, map[string]string{
		"a.go":      "package m\n\nfunc Sum(a, b int) int { return a + b }\n",
		"b.go":      "// +build !ignore_me\n\npackage m\n\nfunc Diff(a, b int) int {\n\treturn a - b\n}\n",
		"a_test.go": "package m\n\nimport \"testing\"\n\nfunc TestDiff(t *testing.T) {\n\tif Diff(3, Sum(0, 1)) != 2 {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n",
		"go.mod":    "module example.com/m\n",
	})

	if plan.Untracked != "" {
		t.Errorf("the functions are not recorded: %s", plan.Untracked)
	}

	funcKey(t, plan, "Sum")
	funcKey(t, plan, "Diff")

	out := string(plan.Files[filepath.Join(dir, "b.go")])
	if !strings.Contains(out, ".Fn(") || strings.Contains(out, "go:build") {
		t.Errorf("the file records its functions and keeps its constraint:\n%s", out)
	}

	install(t, plan)
	compileTests(t, dir)
}
