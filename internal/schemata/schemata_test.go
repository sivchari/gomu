package schemata

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
)

// buildPlan loads files as a module and rewrites it.
func buildPlan(t *testing.T, files map[string]string) (*analysis.TypedPackage, string, []Input, *Plan) {
	t.Helper()

	pkg, dir, inputs := loadPackage(t, files)

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	return pkg, dir, inputs, plan
}

// install overwrites the module in dir with the rewritten package.
func install(t *testing.T, plan *Plan) {
	t.Helper()

	for path, content := range plan.Files {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.MkdirAll(filepath.Dir(plan.RuntimePath), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(plan.RuntimePath, plan.Runtime, 0o600); err != nil {
		t.Fatal(err)
	}
}

// compileTests builds the test binary of the module in dir.
func compileTests(t *testing.T, dir string) string {
	t.Helper()

	bin := filepath.Join(t.TempDir(), "m.test")

	cmd := exec.Command("go", "test", "-c", "-o", bin, "-vet=off", ".")
	cmd.Dir = dir

	buildSlots <- struct{}{}

	defer func() { <-buildSlots }()

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test -c: %v\n%s", err, out)
	}

	return bin
}

// runActive runs the test binary with mutant id switched on and returns its
// output and whether the tests passed.
func runActive(t *testing.T, plan *Plan, bin, dir string, id int) (string, bool) {
	t.Helper()

	cmd := exec.Command(bin, "-test.v", "-test.count=1", "-test.timeout="+fixtureTimeLimit)
	cmd.Dir = dir

	cmd.Env = append(os.Environ(), EnvVar+"="+plan.ActiveValue(id))

	out, err := cmd.CombinedOutput()

	return string(out), err == nil
}

// lineOf returns the 1-based line of the first line of src that contains
// needle.
func lineOf(t *testing.T, src, needle string) int {
	t.Helper()

	for i, line := range strings.Split(src, "\n") {
		if strings.Contains(line, needle) {
			return i + 1
		}
	}

	t.Fatalf("no line contains %q", needle)

	return 0
}

// idOf returns the GOMU_ACTIVE value of the first planned mutant that changes
// original to mutated at the given line.
func idOf(t *testing.T, plan *Plan, inputs []Input, line int, original, mutated string) int {
	t.Helper()

	for _, in := range inputs {
		m := in.Mutant
		if m.Line == line && m.Original == original && m.Mutated == mutated {
			id, ok := plan.ID[in.Index]
			if !ok {
				t.Fatalf("line %d %s -> %s is not switchable: %s", line, original, mutated, plan.Fallback[in.Index])
			}

			return id
		}
	}

	t.Fatalf("no mutant at line %d %s -> %s", line, original, mutated)

	return 0
}

// reasonAt returns why the mutant at line is not switched, or "" if it is.
func reasonAt(plan *Plan, inputs []Input, line int, original, mutated string) (string, bool) {
	for _, in := range inputs {
		m := in.Mutant
		if m.Line == line && m.Original == original && m.Mutated == mutated {
			if _, ok := plan.ID[in.Index]; ok {
				return "", true
			}

			return plan.Fallback[in.Index], true
		}
	}

	return "", false
}

const shortCircuitSrc = `package m

type T struct{ f bool }

var calls int

func op(v bool) bool {
	calls++

	return v
}

func And(a, b bool) bool { return op(a) && op(b) }

func Or(a, b bool) bool { return op(a) || op(b) }

func Guard(p *T) bool { return p != nil && p.f }

func Not(a bool) bool { return !op(a) }
`

const shortCircuitTest = `package m

import (
	"fmt"
	"testing"
)

func TestShortCircuit(t *testing.T) {
	for _, a := range []bool{false, true} {
		for _, b := range []bool{false, true} {
			calls = 0
			r := And(a, b)
			fmt.Printf("And(%v,%v)=%v calls=%d\n", a, b, r, calls)

			calls = 0
			r = Or(a, b)
			fmt.Printf("Or(%v,%v)=%v calls=%d\n", a, b, r, calls)
		}

		calls = 0
		r := Not(a)
		fmt.Printf("Not(%v)=%v calls=%d\n", a, r, calls)
	}

	// Guard must not dereference nil while no mutant is active.
	fmt.Printf("Guard(nil)=%v\n", Guard(nil))
}
`

// TestBuild_ShortCircuitAndSingleEvaluation runs the rewritten program with
// each logical mutant on and checks the values and how often each operand ran:
// && and || stay lazy, and nothing is evaluated twice.
func TestBuild_ShortCircuitAndSingleEvaluation(t *testing.T) {
	t.Parallel()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": shortCircuitSrc, "a_test.go": shortCircuitTest})
	install(t, plan)

	bin := compileTests(t, dir)

	// The original: && and || skip the right operand when the left decides.
	out, ok := runActive(t, plan, bin, dir, 0)
	if !ok {
		t.Fatalf("the original program fails:\n%s", out)
	}

	for _, want := range []string{
		"And(false,true)=false calls=1", "And(true,false)=false calls=2",
		"Or(true,false)=true calls=1", "Or(false,false)=false calls=2",
		"Not(true)=false calls=1", "Guard(nil)=false",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("original output lacks %q:\n%s", want, out)
		}
	}

	// && -> || : the right operand runs when the left is false only.
	andToOr := idOf(t, plan, inputs, lineOf(t, shortCircuitSrc, "func And"), "&&", "||")

	out, _ = runActive(t, plan, bin, dir, andToOr)
	for _, want := range []string{"And(false,true)=true calls=2", "And(true,false)=true calls=1", "And(false,false)=false calls=2"} {
		if !strings.Contains(out, want) {
			t.Errorf("&& -> || output lacks %q:\n%s", want, out)
		}
	}

	// || -> && : the right operand runs when the left is true only.
	orToAnd := idOf(t, plan, inputs, lineOf(t, shortCircuitSrc, "func Or"), "||", "&&")

	out, _ = runActive(t, plan, bin, dir, orToAnd)
	for _, want := range []string{"Or(true,false)=false calls=2", "Or(false,true)=false calls=1", "Or(true,true)=true calls=2"} {
		if !strings.Contains(out, want) {
			t.Errorf("|| -> && output lacks %q:\n%s", want, out)
		}
	}

	// !x -> x evaluates x once.
	notRemoved := idOf(t, plan, inputs, lineOf(t, shortCircuitSrc, "func Not"), "!", "")

	out, _ = runActive(t, plan, bin, dir, notRemoved)
	for _, want := range []string{"Not(true)=true calls=1", "Not(false)=false calls=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("! removal output lacks %q:\n%s", want, out)
		}
	}

	// Guard(nil) dereferences nil when the mutant evaluates the guarded operand.
	guard := lineOf(t, shortCircuitSrc, "func Guard")

	for _, in := range inputs {
		id, switched := plan.ID[in.Index]
		if !switched {
			continue
		}

		out, _ := runActive(t, plan, bin, dir, id)

		wantPanic := false

		if in.Mutant.Line == guard {
			switch in.Mutant.Original {
			case "!=":
				wantPanic = in.Mutant.Mutated == "==" || in.Mutant.Mutated == litTrue
			case "&&":
				wantPanic = in.Mutant.Mutated == "||" || in.Mutant.Mutated == "==" || in.Mutant.Mutated == litRight
			}
		}

		panics := strings.Contains(out, "panic:")
		if panics != wantPanic {
			t.Errorf("mutant %d (%s at line %d): panic = %v\n%s", id, in.Mutant.Description, in.Mutant.Line, panics, out)
		}
	}
}

const onceSrc = `package m

var calls [8]int

func v(i, x int) int {
	calls[i]++

	return x
}

func Arith() int { return v(0, 6) + v(1, 3) }

func Cmp() bool { return v(2, 6) < v(3, 3) }

func Bits() int { return v(4, 6) & v(5, 3) }

func Neg() int { return -v(6, 6) }

func Assign() int {
	x := 1
	x += v(7, 5)

	return x
}
`

const onceTest = `package m

import (
	"fmt"
	"testing"
)

func TestOnce(t *testing.T) {
	fmt.Println("results", Arith(), Cmp(), Bits(), Neg(), Assign())
	fmt.Println("calls", calls)
}
`

// TestBuild_EvaluatesOperandsOnce counts operand calls, including the comparison
// constants that suppress both operands.
func TestBuild_EvaluatesOperandsOnce(t *testing.T) {
	t.Parallel()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": onceSrc, "a_test.go": onceTest})
	install(t, plan)

	bin := compileTests(t, dir)

	switched := 0

	incDecID := idOf(t, plan, inputs, lineOf(t, onceSrc, "calls[i]++"), "++", "--")

	// The mutants that replace an operand or remove a statement change what
	// the test counts on purpose; this checks the operator mutants.
	operators := []int{0}
	forced := make(map[int]bool)

	for _, in := range inputs {
		if id, ok := plan.ID[in.Index]; ok && operatorTypes[in.Mutant.Type] {
			operators = append(operators, id)
			forced[id] = in.Mutant.Type == typeCondBinary && (in.Mutant.Mutated == litTrue || in.Mutant.Mutated == litFalse)
		}
	}

	for _, id := range operators {
		out, ok := runActive(t, plan, bin, dir, id)
		if !ok {
			t.Fatalf("mutant %d: tests failed:\n%s", id, out)
		}

		want := "calls [1 1 1 1 1 1 1 1]"
		if forced[id] {
			want = "calls [1 1 0 0 1 1 1 1]"
		}

		// The one mutant that flips calls[i]++ changes the counts themselves.
		if id != incDecID && !strings.Contains(out, want) {
			t.Errorf("mutant %d: want %s:\n%s", id, want, out)
		}

		if id != 0 {
			switched++
		}
	}

	if switched < 15 {
		t.Errorf("only %d mutants were switched", switched)
	}
}

// operatorTypes are the mutant types that change an operator or a condition
// and leave the operands as they are.
var operatorTypes = map[string]bool{
	typeArithBinary: true, typeArithAssign: true, typeArithIncDec: true,
	typeBitBinary: true, typeBitAssign: true, typeCondBinary: true,
	typeLogicBinary: true, typeLogicNot: true, typeInvertNeg: true,
	typeSelfAssign: true, typeBranchCond: true, typeLoopCond: true,
	typeBreakCont: true, typeErrorNilify: true,
}

const compileSrc = `package m

import "errors"

func Cond(a int) int {
	if v := a * 2; v > 3 {
		return 1
	} else {
		return 2
	}
}

func Forever(xs []int) int {
	for {
		for _, x := range xs {
			if x > 0 {
				break
			}
		}

		return 3
	}
}

func Sw(n int) int {
	switch {
	case n > 0:
		return 1
	default:
		return 2
	}
}

func Loop(xs []int) (n int) {
	for i := range xs {
		if xs[i] < 0 {
			continue
		}

		n += xs[i]
	}

	return
}

func Err(x int) error {
	err := errors.New("x")
	if x > 0 {
		return err
	}

	return nil
}

func Unused(b bool) int {
	n := 0
	if m := n + 1; b {
		n = m
	}

	return n
}
`

// TestBuild_CompilesWhereVariablesAndReturnsMatter feeds shapes that tempt a
// rewrite into "declared and not used" or "missing return": none of the
// switchable mutants may be given up for not compiling, and the result type
// checks.
func TestBuild_CompilesWhereVariablesAndReturnsMatter(t *testing.T) {
	t.Parallel()

	_, _, inputs, plan := buildPlan(t, map[string]string{"a.go": compileSrc})

	for _, in := range inputs {
		if reason, ok := plan.Fallback[in.Index]; ok && strings.Contains(reason, "does not compile") {
			t.Errorf("%s at line %d: %s", in.Mutant.Description, in.Mutant.Line, reason)
		}
	}

	if len(plan.ID) == 0 {
		t.Fatal("nothing was switched")
	}
}

const constSrc = `package m

const K = 2 * 3

var Arr [K + 1]int

func F(x int) int {
	const local = 4 + 4

	return x + local
}

func G(s uint) uint { return 1 << s }

func H(x int) int {
	var y int
	for i := 0; i < x; i++ {
		y++
	}

	if v, ok := m[x]; ok {
		y += v
	}

	return y
}

var m = map[int]int{}

func Shift(x int) int { return x << 2.0 }
`

// TestBuild_FallsBackWhereASwitchCannotBeWritten checks that constant
// expressions and shifts the helper cannot type are left to the
// overlay path, and that the neighbours are still switched.
func TestBuild_FallsBackWhereASwitchCannotBeWritten(t *testing.T) {
	t.Parallel()

	_, _, inputs, plan := buildPlan(t, map[string]string{"a.go": constSrc})

	for _, tc := range []struct {
		needle           string
		original, mutant string
		reason           string
	}{
		{"const K", "*", "+", "constant expression"},
		{"var Arr", "+", "-", "constant expression"},
		{"const local", "+", "-", "constant expression"},
		{"x << 2.0", "<<", ">>", "does not compile"},
	} {
		line := lineOf(t, constSrc, tc.needle)

		reason, found := reasonAt(plan, inputs, line, tc.original, tc.mutant)
		if !found {
			t.Errorf("%s: no mutant %s -> %s", tc.needle, tc.original, tc.mutant)

			continue
		}

		if reason == "" || !strings.Contains(reason, tc.reason) {
			t.Errorf("%s %s -> %s: reason %q, want one containing %q", tc.needle, tc.original, tc.mutant, reason, tc.reason)
		}
	}

	// Their neighbours are switched.
	for _, tc := range []struct {
		needle           string
		original, mutant string
	}{{"return x + local", "+", "-"}, {"return 1 << s", "<<", ">>"}, {"y++", "++", "--"}, {"y += v", "+=", "-="}, {"i++", "++", "--"}} {
		line := lineOf(t, constSrc, tc.needle)

		if reason, found := reasonAt(plan, inputs, line, tc.original, tc.mutant); !found || reason != "" {
			t.Errorf("%s %s -> %s should be switched, got %q (found %v)", tc.needle, tc.original, tc.mutant, reason, found)
		}
	}
}

const linesSrc = `package m

func Rank(a, b int) int {
	return a +
		b*
			2
}

func Cond(a, b int) bool {
	if a <
		b &&
		a > 0 {
		return true
	}

	return false
}

func Acc(xs []int) int {
	t := 0
	for _, x := range xs {
		t += x +
			1
	}

	return t
}

func End() int { return 1 }
`

// TestBuild_KeepsLineNumbers parses the rewritten file, honouring its line
// directives, and checks that every function, return statement and block end
// is on the line it had before.
func TestBuild_KeepsLineNumbers(t *testing.T) {
	t.Parallel()

	pkg, dir, _, plan := buildPlan(t, map[string]string{"a.go": linesSrc})

	path := filepath.Join(dir, "a.go")

	rewritten, ok := plan.Files[path]
	if !ok {
		t.Fatal("a.go was not rewritten")
	}

	if bytes.Equal(rewritten, []byte(linesSrc)) {
		t.Fatal("the rewrite changed nothing")
	}

	lines := func(fset *token.FileSet, f *ast.File) []string {
		var got []string

		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				// The source has none: these are the values a recording run
				// compares.
				return false
			case *ast.FuncDecl:
				got = append(got, "func "+n.Name.Name+"@"+strconv.Itoa(fset.Position(n.Pos()).Line)+"-"+strconv.Itoa(fset.Position(n.End()).Line))
			case *ast.ReturnStmt:
				got = append(got, "return@"+strconv.Itoa(fset.Position(n.Pos()).Line))
			}

			return true
		})

		return got
	}

	origFset := token.NewFileSet()

	orig, err := parser.ParseFile(origFset, path, linesSrc, 0)
	if err != nil {
		t.Fatal(err)
	}

	newFset := token.NewFileSet()

	rewrittenAST, err := parser.ParseFile(newFset, path, rewritten, 0)
	if err != nil {
		t.Fatalf("the rewritten file does not parse: %v\n%s", err, rewritten)
	}

	if want, got := lines(origFset, orig), lines(newFset, rewrittenAST); !slices.Equal(want, got) {
		t.Errorf("positions moved:\nwant %v\n got %v\n%s", want, got, rewritten)
	}

	// Nothing here needs a line directive, which a compiler before go1.26.3
	// cannot take in front of a loop.
	if want, got := strings.Count(linesSrc, "\n"), bytes.Count(rewritten, []byte("\n")); want != got {
		t.Errorf("the rewrite has %d lines, want %d:\n%s", got, want, rewritten)
	}

	_ = pkg
}

const collisionSrc = `package m

func gomuRT() int { return 1 }

func F(a, b int) int { return a + b }
`

// TestBuild_NameCollisionGivesUpOnThePackage checks that a package that uses
// a helper's name is reported as a whole instead of being half rewritten.
func TestBuild_NameCollisionGivesUpOnThePackage(t *testing.T) {
	t.Parallel()

	pkg, _, inputs := loadPackage(t, map[string]string{"a.go": collisionSrc})

	if _, err := Build(pkg, inputs); err == nil {
		t.Error("Build must fail when the package already declares gomuRT")
	}
}

// TestBuild_RuntimePackageIsAnOverlayOnlyPackage checks where the runtime goes
// and that an existing directory of that name is left alone.
func TestBuild_RuntimePackageIsAnOverlayOnlyPackage(t *testing.T) {
	t.Parallel()

	_, dir, _, plan := buildPlan(t, map[string]string{"a.go": "package m\n\nfunc F(a, b int) int { return a + b }\n"})

	if want := filepath.Join(dir, "internal", "gomurt", "gomurt.go"); plan.RuntimePath != want {
		t.Errorf("RuntimePath = %s, want %s", plan.RuntimePath, want)
	}

	if plan.RuntimeImport != "example.com/m/internal/gomurt" {
		t.Errorf("RuntimeImport = %s", plan.RuntimeImport)
	}

	if !bytes.Contains(plan.Files[filepath.Join(dir, "a.go")], []byte(`import gomuRT "example.com/m/internal/gomurt"`)) {
		t.Errorf("the rewritten file must import the runtime:\n%s", plan.Files[filepath.Join(dir, "a.go")])
	}

	pkg, _, inputs := loadPackage(t, map[string]string{"a.go": "package m\n\nfunc F(a, b int) int { return a + b }\n", "internal/gomurt/x.go": "package gomurt\n"})
	if _, err := Build(pkg, inputs); err == nil {
		t.Error("Build must not shadow a directory that exists")
	}
}

// TestBuild_IgnoresAnotherBuildsActiveValue runs a binary with a GOMU_ACTIVE
// that carries another nonce, as an outer gomu run would leave in the
// environment: no mutant may be switched on.
func TestBuild_IgnoresAnotherBuildsActiveValue(t *testing.T) {
	t.Parallel()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": shortCircuitSrc, "a_test.go": shortCircuitTest})
	install(t, plan)

	bin := compileTests(t, dir)
	id := idOf(t, plan, inputs, lineOf(t, shortCircuitSrc, "func And"), "&&", "||")

	for _, value := range []string{"deadbeef:" + strconv.Itoa(id), strconv.Itoa(id), plan.Nonce + ":x", ""} {
		cmd := exec.Command(bin, "-test.v", "-test.count=1")
		cmd.Dir = dir

		cmd.Env = append(os.Environ(), EnvVar+"="+value)

		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "And(false,true)=false calls=1") {
			t.Errorf("GOMU_ACTIVE=%q switched a mutant on: %v\n%s", value, err, out)
		}
	}

	out, _ := runActive(t, plan, bin, dir, id)
	if !strings.Contains(out, "And(false,true)=true calls=2") {
		t.Errorf("the right nonce must switch the mutant on:\n%s", out)
	}
}

const recoverSrc = `package m

func Safe(a, b int) (n int) {
	defer func() {
		if r := recover(); r != nil {
			n = a + b
		}
	}()

	panic("x")
}

func Plain(a, b int) int { return a + b }
`

func TestBuild_LeavesCodeThatCallsRecover(t *testing.T) {
	t.Parallel()

	_, _, inputs, plan := buildPlan(t, map[string]string{"a.go": recoverSrc})

	// The if statement contains the call; its condition mutants stay out.
	reason, found := reasonAt(plan, inputs, lineOf(t, recoverSrc, "recover()"), "r != nil", "true")
	if !found || !strings.Contains(reason, "recover") {
		t.Errorf("an if statement that calls recover must stay out: %q (found %v)", reason, found)
	}

	if reason, found := reasonAt(plan, inputs, lineOf(t, recoverSrc, "func Plain"), "+", "-"); !found || reason != "" {
		t.Errorf("Plain must be switched: %q", reason)
	}
}

// TestBuild_RewritesModulesThatPredateGenerics checks that a module whose go
// directive is older than go1.18, as many libraries' still is, is rewritten
// like any other: each rewritten file asks for go1.18 on its own, keeping its
// own build constraint and the line numbers of the original, and the result
// builds and switches a mutant on.
func TestBuild_RewritesModulesThatPredateGenerics(t *testing.T) {
	t.Parallel()

	const taggedSrc = "//go:build !ignore_me\n// +build !ignore_me\n\n// Package m is old.\npackage m\n\nfunc Tagged(a, b int) int { return a + b }\n"

	const test = "package m\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\tif Sum(1, 2) != 3 || Tagged(1, 2) != 3 {\n\t\tt.Fatal(\"wrong sum\")\n\t}\n}\n"

	const plainSrc = "// Package m is old.\npackage m\n\nfunc Sum(a, b int) int {\n\treturn a +\n\t\tb\n}\n"

	for name, goMod := range map[string]string{
		"go1.12":       "module example.com/m\n\ngo 1.12\n",
		"go1.17":       "module example.com/m\n\ngo 1.17\n",
		"no directive": "module example.com/m\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, dir, inputs, plan := buildPlan(t, map[string]string{
				"a.go": plainSrc, "b.go": taggedSrc, "a_test.go": test, "go.mod": goMod,
			})

			plain := string(plan.Files[filepath.Join(dir, "a.go")])
			if !strings.HasPrefix(plain, "//go:build go1.18\n\n// Package m is old.\npackage m;") {
				t.Errorf("a file without a constraint must get one that moves no line:\n%s", plain)
			}

			fset := token.NewFileSet()

			f, err := parser.ParseFile(fset, "a.go", plain, 0)
			if err != nil {
				t.Fatalf("the rewritten file does not parse: %v\n%s", err, plain)
			}

			for _, decl := range f.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "Sum" {
					if got, want := fset.Position(fn.Pos()).Line, lineOf(t, plainSrc, "func Sum"); got != want {
						t.Errorf("func Sum is on line %d, want %d", got, want)
					}
				}
			}

			tagged := string(plan.Files[filepath.Join(dir, "b.go")])
			if !strings.HasPrefix(tagged, "//go:build (!ignore_me) && go1.18\n// +build !ignore_me\n") {
				t.Errorf("a file with a constraint must keep it:\n%s", tagged)
			}

			if !strings.HasPrefix(string(plan.Runtime), "//go:build go1.18\n\n") {
				t.Errorf("the runtime package must ask for generics:\n%.80s", plan.Runtime)
			}

			install(t, plan)

			bin := compileTests(t, dir)

			if out, ok := runActive(t, plan, bin, dir, 0); !ok {
				t.Fatalf("the rewritten module fails its tests with no mutant on:\n%s", out)
			}

			id := idOf(t, plan, inputs, lineOf(t, plainSrc, "return a +"), "+", "-")
			if out, ok := runActive(t, plan, bin, dir, id); ok {
				t.Errorf("the mutant of the old module was not killed:\n%s", out)
			}

			id = idOf(t, plan, inputs, lineOf(t, taggedSrc, "func Tagged"), "+", "-")
			if out, ok := runActive(t, plan, bin, dir, id); ok {
				t.Errorf("the mutant of the constrained file was not killed:\n%s", out)
			}
		})
	}
}

// TestBuild_RefusesAFileConstrainedByPlusBuildOnly checks that a file whose
// only constraint is the pre-go1.17 form is left to the overlay engine, as a
// //go:build line added to it would silently replace the constraint.
func TestBuild_RefusesAFileConstrainedByPlusBuildOnly(t *testing.T) {
	t.Parallel()

	pkg, _, inputs := loadPackage(t, map[string]string{
		"a.go":    "package m\n\nfunc Sum(a, b int) int { return a + b }\n",
		"b.go":    "// +build !ignore_me\n\npackage m\n\nfunc Diff(a, b int) int { return a - b }\n",
		"go.mod":  "module example.com/m\n\ngo 1.12\n",
		"doc.txt": "",
	})

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatal(err)
	}

	var plain, old int

	for i, in := range inputs {
		_, switched := plan.ID[i]

		switch filepath.Base(in.Path) {
		case "a.go":
			if switched {
				plain++
			}
		case "b.go":
			if switched || !strings.Contains(plan.Fallback[i], "+build") {
				t.Errorf("a // +build-only file: switched %v, reason %q", switched, plan.Fallback[i])
			}

			old++
		}
	}

	if plain == 0 || old == 0 {
		t.Errorf("the fixture must have mutants in both files (switched in a.go: %d, in b.go: %d)", plain, old)
	}
}

const missingReturnSrc = `package m

func Forever(x int) int {
	for {
		if x > 0 {
			continue
		}

		return 1
	}
}

func Other(a, b int) int { return a + b }
`

// TestBuild_DemotesAFunctionWhoseErrorIsInNoSite covers the mutants the
// executor never passes to Build, because they do not compile on their own:
// turning the continue of Forever into a break leaves it without a final
// return, an error that is reported at the closing brace rather than in the
// text of any site. The function's sites go; the rest stays.
func TestBuild_DemotesAFunctionWhoseErrorIsInNoSite(t *testing.T) {
	t.Parallel()

	// Only the mutants that change an operator or a condition: a function with
	// a statement that is skipped at run time ends in a terminator instead
	// (see TestBuild_EndsAFunctionThatSkipsStatementsInAPanic).
	pkg, _, all := loadPackage(t, map[string]string{"a.go": missingReturnSrc})

	var inputs []Input

	for _, in := range all {
		if operatorTypes[in.Mutant.Type] {
			inputs = append(inputs, in)
		}
	}

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatal(err)
	}

	forever := lineOf(t, missingReturnSrc, "x > 0")

	reason, found := reasonAt(plan, inputs, forever, ">", "<")
	if !found || !strings.Contains(reason, "does not compile") {
		t.Errorf("a site of Forever: reason %q (found %v), want it demoted", reason, found)
	}

	if reason, found := reasonAt(plan, inputs, lineOf(t, missingReturnSrc, "func Other"), "+", "-"); !found || reason != "" {
		t.Errorf("Other must stay switched, got %q (found %v)", reason, found)
	}
}
