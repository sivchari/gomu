package schemata

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// These tests plan rewrites in the test process, without the Go toolchain, and
// look at which mutants get their values compared. A comparison that never sees
// a difference reports the mutant as surviving without running it, so each of
// the things observe.go refuses has a case here.

const decisionPreamble = `package m

import "q"

type T struct {
	ok bool
	n  int
}

func (T) M() bool { return true }

type I interface{ M() bool }

type Flag bool

type Alias = bool

type List[V any] []V

func gen[V any]() {}

func truth() bool { return true }

func num() int { return 1 }

func addr() *int { return nil }

var _ = q.Yes
`

const decisionParams = "a, b int, f, g bool, s *T, xs []int, arr [3]int, str string, " +
	"table map[string]int, ch chan int, i I, h func() bool, ptr *[3]int, x, y Flag, err error, " +
	"bs []bool, bch chan bool, mb map[int]bool"

// source is a type-checked source file as far as Build has planned it.
type source struct {
	b      *builder
	fi     *fileInfo
	inputs []Input
}

// typeCheck parses and type-checks src and returns a builder that holds the
// file.
func typeCheck(t *testing.T, path, src string, opts ...Option) (*builder, *fileInfo) {
	t.Helper()

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Uses:       map[*ast.Ident]types.Object{},
		Defs:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Instances:  map[*ast.Ident]types.Instance{},
	}

	conf := types.Config{Importer: importerFunc(func(path string) (*types.Package, error) {
		pkg := types.NewPackage(path, path)
		pkg.Scope().Insert(types.NewVar(token.NoPos, pkg, "Yes", types.Typ[types.Bool]))
		pkg.MarkComplete()

		return pkg, nil
	})}

	pkg, err := conf.Check("m", fset, []*ast.File{f}, info)
	if err != nil {
		t.Fatal(err)
	}

	b := &builder{
		pkg:    &analysis.TypedPackage{Path: "m", Fset: fset, Files: []*ast.File{f}, Info: info, Types: pkg},
		byPath: map[string]*fileInfo{},
		plan: &Plan{
			Fallback: map[int]string{}, ID: map[int]int{}, Key: map[int]int{}, Compared: map[int]bool{},
			RuntimeImport: "m/internal/gomurt",
		},
		faulting: faults([]*ast.File{f}),
	}

	for _, opt := range opts {
		opt(b)
	}

	fi := &fileInfo{path: path, ast: f, tok: fset.File(f.FileStart), src: []byte(src)}
	b.files, b.byPath[path] = []*fileInfo{fi}, fi

	return b, fi
}

// planned plans the mutants of src, with every operator replacement if all.
func planned(t *testing.T, src string, all bool) source {
	t.Helper()

	path := filepath.Join(t.TempDir(), "a.go")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	engine, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	engine.SetAllMutants(all)
	// The same mutants, found much sooner in a file of many functions.
	engine.SetCompareByDeclaration(true)

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatal(err)
	}

	out := source{}
	out.b, out.fi = typeCheck(t, path, src)

	for i, m := range mutants {
		out.inputs = append(out.inputs, Input{Index: i, Path: path, Mutant: m})
	}

	out.b.collect(out.inputs)
	out.b.assignIDs()
	out.b.linkObservations()

	return out
}

// decision tells where the values of the mutant in are compared: "point" with
// the expression that is evaluated again, the kind of comparison at its
// operator, or nothing.
func (s source) decision(in Input) string {
	var out []string

	for _, site := range s.fi.sites {
		for _, o := range site.compared() {
			if o.index == in.Index {
				out = append(out, "point "+string(s.fi.src[site.start:site.end]))
			}
		}

		for _, w := range site.watch {
			for _, v := range site.members() {
				if v.id == w.id && v.in.Index == in.Index {
					out = append(out, []string{"value", "left", "compare", "swap"}[w.kind])
				}
			}
		}
	}

	return strings.Join(out, ", ")
}

// mutantIn returns the only mutant in the function fn that changes original to
// mutated.
func (s source) mutantIn(t *testing.T, fn, original, mutated string) Input {
	t.Helper()

	var found []Input

	for _, decl := range s.fi.ast.Decls {
		d, ok := decl.(*ast.FuncDecl)
		if !ok || d.Name.Name != fn {
			continue
		}

		start, end, _ := offsets(s.fi.tok, d)

		for _, in := range s.inputs {
			m := in.Mutant
			if m.StartOffset >= start && m.EndOffset <= end && m.Original == original && m.Mutated == mutated {
				found = append(found, in)
			}
		}
	}

	if len(found) != 1 {
		t.Fatalf("%s: %d mutants change %q to %q", fn, len(found), original, mutated)
	}

	return found[0]
}

type decisionCase struct {
	name string
	// result and body are of a function with decisionParams.
	result, body string
	// tparams is its type parameter list, and params more parameters.
	tparams, params   string
	original, mutated string
	want              string
}

func checkDecisions(t *testing.T, all bool, cases []decisionCase) {
	t.Helper()

	src := decisionPreamble

	for n, c := range cases {
		params := decisionParams
		if c.params != "" {
			params += ", " + c.params
		}

		src += fmt.Sprintf("\nfunc c%d%s(%s) %s {\n%s\n}\n", n, c.tparams, params, c.result, c.body)
	}

	s := planned(t, src, all)

	for n, c := range cases {
		in := s.mutantIn(t, fmt.Sprintf("c%d", n), c.original, c.mutated)
		if got := s.decision(in); got != c.want {
			t.Errorf("%s: %q -> %q is compared as %q, want %q", c.name, c.original, c.mutated, got, c.want)
		}
	}

	checkPoints(t, s.fi)
}

// checkPoints checks that each expression has at most one point, which goes
// around the site of the same code.
func checkPoints(t *testing.T, fi *fileInfo) {
	t.Helper()

	for i, x := range fi.sites {
		for _, y := range fi.sites[i+1:] {
			if x.start == y.start && x.end == y.end && y.form == formObserve {
				t.Errorf("a point of %s comes after another site of the same code", fi.src[y.start:y.end])
			}
		}
	}
}

// TestPlan_PointsHoldOnlyPureExpressions checks what a point, which is evaluated
// once more for each mutant, may hold: nothing that runs code of the program,
// touches a channel or reads a map.
func TestPlan_PointsHoldOnlyPureExpressions(t *testing.T) {
	t.Parallel()

	pure := []string{
		"s.ok", "q.Yes", "!f", "-a == 0", "xs[0] == 0", "arr[0] == 0", "ptr[0] == 0", "str[0] == 0",
		"len(xs) == 0", "cap(xs) == 0", "min(a, b) == 0", "max(a, b) == 0", "int64(a) == 0",
		"len(List[int](xs)) == 0",
		"gen[int] == nil",
	}
	impure := []string{
		"truth()", "i.M()", "s.M()", "h()", "i.M != nil",
		"func() {} != nil", "[]int{a}[0] == 0", "(T{n: a}).n == 0", "&a == nil", "<-ch == 0",
		"table[str] == 0", "len(append(xs, a)) == 0",
		// What comes first stays refused whatever follows it, as an operand of
		// the same operator.
		"truth() == s.ok", "truth() == !f", "addr() == &a", "truth() == <-bch", "truth() == bs[0]",
		"num() == len(xs)", "truth() == i.M()", "truth() == mb[0]",
	}

	var cases []decisionCase

	add := func(c decisionCase, operand string, accepted bool) {
		c.name, c.result = operand, "bool"
		c.body = "return " + operand + " || a < b"
		c.original, c.mutated = "<", "<="
		c.want = "point a < b"

		if accepted {
			c.want = "point " + operand + " || a < b"
		}

		cases = append(cases, c)
	}

	for _, operand := range pure {
		add(decisionCase{}, operand, true)
	}

	for _, operand := range impure {
		add(decisionCase{}, operand, false)
	}

	// A type parameter may stand for a map.
	add(decisionCase{tparams: "[K ~map[int]int]", params: "k K"}, "k[0] == 0", false)
	add(decisionCase{tparams: "[K ~[]int]", params: "k K"}, "k[0] == 0", false)

	checkDecisions(t, false, cases)
}

// TestPlan_PointIsTheLargestBool checks which expression around a mutant is
// compared.
func TestPlan_PointIsTheLargestBool(t *testing.T) {
	t.Parallel()

	// The longest string that keeps str == "..." within the 512 bytes of a
	// point.
	long := strings.Repeat("x", 512-len(`str == ""`))
	sum := "a - (" + strings.Repeat("a * ", 128) + "a)"

	less := func(name, body, want string) decisionCase {
		return decisionCase{name: name, result: "bool", body: body, original: "<", mutated: "<=", want: want}
	}

	checkDecisions(t, false, []decisionCase{
		less("an operand of a bool", "return !(a < b) && f", "point !(a < b) && f"),
		less("beside a call", "return truth() && (a < b)", "point (a < b)"),
		less("an alias of bool", "var r Alias = a < b\nreturn r", "point a < b"),
		less("an if condition", "if a < b {\nreturn f\n}\nreturn g", "point a < b"),
		less("a for condition", "for a < b {\nb--\n}\nreturn g", "point a < b"),
		{
			name: "below a comparison", result: "bool", body: "return a+1 < b",
			original: "+", mutated: "-", want: "point a+1 < b",
		},
		{
			name: "a condition forced", result: "bool", body: "if a < b {\nreturn f\n}\nreturn g",
			original: "a < b", mutated: "true", want: "point a < b",
		},
		{
			name: "a named bool", result: "Flag", body: "return a < b",
			original: "<", mutated: "<=", want: "value",
		},
		{
			name: "a constant", result: "bool", body: "return 1 < 2",
			original: "<", mutated: "<=", want: "",
		},
		{
			name: "a constant beside a variable", result: "bool", body: "return 1 < 2 || f",
			original: "<", mutated: "<=", want: "point 1 < 2 || f",
		},
		{
			name: "as long as a point may be", result: "bool", body: `return str == "` + long + `"`,
			original: "==", mutated: "<=", want: `point str == "` + long + `"`,
		},
		{
			name: "too long", result: "bool", body: `return str == "` + long + `x"`,
			original: "==", mutated: "<=", want: "value",
		},
		{
			name: "long and no bool", result: "int", body: "return " + sum,
			original: "-", mutated: "+", want: "value",
		},
	})
}

// TestPlan_ComparesAtTheOperator checks which mutants of no point are compared
// by the helper at their operator. The operands call a function, so that there
// is no point.
func TestPlan_ComparesAtTheOperator(t *testing.T) {
	t.Parallel()

	binary := func(name, result, body, original, mutated, want string) decisionCase {
		return decisionCase{
			name: name, result: result, body: body, original: original, mutated: mutated, want: want,
		}
	}

	checkDecisions(t, false, []decisionCase{
		binary("arithmetic", "int", "return num() + a", "+", "-", "value"),
		binary("arithmetic without a call", "int", "return a + b", "+", "-", "value"),
		binary("bits", "int", "return num() & a", "&", "|", "value"),
		binary("shift", "int", "return num() << 1", "<<", ">>", "value"),
		binary("negation", "int", "return -num()", "-", "+", "value"),
		binary("comparison", "bool", "return num() < b", "<", "<=", "value"),
		binary("comparison forced", "bool", "return num() < b", "<", "false", ""),
		binary("error replaced by nil", "error", "return err", "err", "nil", "value"),
		binary("returned zero", "(int, error)", "return 7, err", "7", "0", ""),
		binary("!", "bool", "return !truth()", "!", "", ""),
		binary("assignment", "int", "a += num()\nreturn a", "+=", "-=", ""),
		binary("left of &&", "bool", "return truth() && f", "&&", "left operand", "left"),
		binary("== for &&", "bool", "return truth() && f", "&&", "==", "compare"),
		binary("right of &&", "bool", "return truth() && f", "&&", "right operand", ""),
		binary("false for &&", "bool", "return truth() && f", "&&", "false", ""),
		binary("!= for ||", "bool", "return truth() || f", "||", "!=", "compare"),
		binary("true for ||", "bool", "return truth() || f", "||", "true", ""),
	})

	checkDecisions(t, true, []decisionCase{
		// != gives another value than == every time.
		binary("!= for ==", "bool", "return num() == b", "==", "!=", ""),
		binary("== for !=", "bool", "return num() != b", "!=", "==", ""),
		binary("<= for ==", "bool", "return num() == b", "==", "<=", "value"),
		binary("< for !=", "bool", "return num() != b", "!=", "<", "value"),
		binary("< for ==", "bool", "return num() == b", "==", "<", "value"),
		binary("!= for <", "bool", "return num() < b", "<", "!=", "value"),
		binary("== for <", "bool", "return num() < b", "<", "==", "value"),
		binary("== for <=", "bool", "return num() <= b", "<=", "==", "value"),
		binary("|| for &&", "bool", "return truth() && f", "&&", "||", "swap"),
		// What the second operand does happens or not, whatever it yields.
		binary("|| for && of two calls", "bool", "return truth() && truth()", "&&", "||", ""),
	})
}

// TestObserve_PlansOnlyWhatTheMutantReplaces checks the mutants that have no
// expression to put in the place of another, whatever the generator gives.
func TestObserve_PlansOnlyWhatTheMutantReplaces(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, code             string
		node                   ast.Node
		typ, original, mutated string
		// want is the point as the mutant has it, or nothing.
		want  string
		blind bool
	}{
		{"if condition", "if f {\n}", (*ast.IfStmt)(nil), typeBranchCond, "f", "true", "(true)", false},
		{"if removed", "if f {\n}", (*ast.IfStmt)(nil), typeAssignRemoval, "", "gone", "", false},
		{"if otherwise", "if f {\n}", (*ast.IfStmt)(nil), typeStmtRemoval, "", "gone", "", false},
		{"no values", "if f {\n}", (*ast.IfStmt)(nil), typeBranchCond, "f", "true", "", true},
		{"for condition", "for f {\n}", (*ast.ForStmt)(nil), typeLoopCond, "f", "false", "(false)", false},
		{"for otherwise", "for f {\n}", (*ast.ForStmt)(nil), typeBranchCond, "f", "false", "", false},
		{"for removed", "for f {\n}", (*ast.ForStmt)(nil), typeStmtRemoval, "", "gone", "", false},
		{"for without condition", "for {\n}", (*ast.ForStmt)(nil), typeLoopCond, "", "false", "", false},
		{"number", "_ = n == 10", (*ast.BasicLit)(nil), typeBoundary, "10", "11", "n == (11)", false},
		{"string", `_ = str == "q"`, (*ast.BasicLit)(nil), typeStringLit, `"q"`, `""`, `str == ("")`, false},
		{"number removed", "_ = n == 10", (*ast.BasicLit)(nil), typeAssignRemoval, "10", "11", "", false},
		{"number returned", "_ = n == 10", (*ast.BasicLit)(nil), "z", "10", "11", "", false},
		{"!", "_ = !f", (*ast.UnaryExpr)(nil), typeLogicNot, "!", "", "((f))", false},
		{"! as -", "_ = !f", (*ast.UnaryExpr)(nil), typeInvertNeg, "-", "+", "", false},
		{"! otherwise", "_ = !f", (*ast.UnaryExpr)(nil), "a", "!", "", "", false},
		{"! after all types", "_ = !f", (*ast.UnaryExpr)(nil), "z", "!", "", "", false},
		{"-", "_ = -n == 0", (*ast.UnaryExpr)(nil), typeInvertNeg, "-", "+", "((n)) == 0", false},
		{"- as !", "_ = -n == 0", (*ast.UnaryExpr)(nil), typeLogicNot, "!", "", "", false},
		{"- before all types", "_ = -n == 0", (*ast.UnaryExpr)(nil), "a", "-", "+", "", false},
		{"- otherwise", "_ = -n == 0", (*ast.UnaryExpr)(nil), "z", "-", "+", "", false},
		{"^", "_ = ^n == 0", (*ast.UnaryExpr)(nil), typeInvertNeg, "-", "+", "", false},
		{"+", "_ = +n == 0", (*ast.UnaryExpr)(nil), typeInvertNeg, "-", "+", "", false},
		{"binary", "_ = f && g", (*ast.BinaryExpr)(nil), typeLogicBinary, "&&", "||", "((f) || (g))", false},
		{"left", "_ = f && g", (*ast.BinaryExpr)(nil), typeLogicBinary, "&&", litLeft, "((f))", false},
		{"right", "_ = f && g", (*ast.BinaryExpr)(nil), typeLogicBinary, "&&", litRight, "((g))", false},
		{"forced", "_ = f && g", (*ast.BinaryExpr)(nil), typeLogicBinary, "&&", litFalse, "(false)", false},
		{"other kind", "_ = f && g", (*ast.BinaryExpr)(nil), typeBitAssign, "&&", "||", "", false},
		{"earlier operator", "_ = f && g", (*ast.BinaryExpr)(nil), typeLogicBinary, "!=", "||", "", false},
		{"later operator", "_ = f && g", (*ast.BinaryExpr)(nil), typeLogicBinary, "||", "&&", "", false},
		{"statement", "return", (*ast.ReturnStmt)(nil), typeStmtRemoval, "", "gone", "", false},
	}

	for _, c := range cases {
		var opts []Option
		if c.blind {
			opts = append(opts, WithoutValues())
		}

		src := "package m\n\nfunc F(f, g bool, n int, str string) {\n" + c.code + "\n}\n"
		b, fi := typeCheck(t, "a.go", src, opts...)

		var (
			stack []ast.Node
			nc    nodeContext
		)

		ast.Inspect(fi.ast, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]

				return true
			}

			if nc.node == nil && fmt.Sprintf("%T", n) == fmt.Sprintf("%T", c.node) {
				nc = nodeContext{node: n, parents: slices.Clone(stack)}
			}

			stack = append(stack, n)

			return true
		})

		points := map[ast.Expr]*site{}
		b.observe(fi, points, nc, Input{Mutant: mutation.Mutant{Type: c.typ, Original: c.original, Mutated: c.mutated}})

		var got []string

		for _, s := range fi.sites {
			for _, o := range s.obs {
				got = append(got, o.text)
			}
		}

		// The spacing of the point is not what matters.
		if strings.ReplaceAll(strings.Join(got, ", "), " ", "") != strings.ReplaceAll(c.want, " ", "") {
			t.Errorf("%s: planned %q, want %q", c.name, got, c.want)
		}
	}
}

// TestRender_WrapsTheFirstOperandThatIsWatched checks the wrapper of && and ||:
// it is written where a mutant is watched, one being enough, it is told which
// operator it is in, it is given the second operand only where that can be
// evaluated once more, and what is written compiles.
func TestRender_WrapsTheFirstOperandThatIsWatched(t *testing.T) {
	t.Parallel()

	// With every replacement, && and || have the one swapped mutant.
	s := planned(t, `package m

func truth() bool { return true }

func Or(f bool) bool { return truth() || f }

func And(f bool) bool { return truth() && f }

func Unwatched() bool { return truth() || truth() }
`, true)
	minimal := planned(t, `package m

func truth() bool { return true }

func Impure(f bool) bool { return f && truth() }
`, false)

	for _, c := range []struct {
		s        source
		fn, want string
	}{
		{s, "Or", "false, truth(), func() bool { return f })"},
		{s, "And", "true, truth(), func() bool { return f })"},
		{s, "Unwatched", ""},
		{minimal, "Impure", ", nil)"},
	} {
		if err := c.s.b.checkRuntime(); err != nil {
			t.Fatal(err)
		}

		c.s.b.render(c.s.fi)

		if bad, err := c.s.b.check(); err != nil || len(bad) > 0 {
			t.Fatalf("the rewritten file does not compile: %v %v\n%s", err, bad, c.s.fi.out)
		}

		_, line, _ := strings.Cut(string(c.s.fi.out), "func "+c.fn)
		line, _, _ = strings.Cut(line, "\n")
		_, wrapper, _ := strings.Cut(line, ".Logic(")

		if c.want == "" && wrapper != "" || !strings.Contains(wrapper, c.want) {
			t.Errorf("%s: want a wrapper with %q: %s", c.fn, c.want, line)
		}

		if c.fn == "Impure" && !strings.Contains(wrapper, ", true, ") {
			t.Errorf("%s: the wrapper of && is not told so: %s", c.fn, line)
		}
	}
}

// TestPlan_WithoutValuesComparesNothing checks that neither a point nor an
// operator compares.
func TestPlan_WithoutValuesComparesNothing(t *testing.T) {
	t.Parallel()

	b, fi := typeCheck(t, "a.go", "package m\n\nfunc F(a, b int) int { return a + b }\n", WithoutValues())
	fi.sites = []*site{{form: formArith, vars: []variant{{tok: token.SUB}}}}

	b.linkObservations()

	if got := fi.sites[0].watch; len(got) != 0 {
		t.Errorf("watched: %v", got)
	}
}

// TestRender_WritesOnlyPointsThatCompare checks that a point is written where a
// mutant of it is switched, one being enough, and nowhere else.
func TestRender_WritesOnlyPointsThatCompare(t *testing.T) {
	t.Parallel()

	s := planned(t, "package m\n\nfunc F(a, b bool) bool { return !a }\n", false)

	render := func() string {
		s.b.render(s.fi)

		return string(s.fi.out)
	}

	if out := render(); strings.Count(out, ".Alt{") != 1 {
		t.Errorf("the point of the one mutant is not written:\n%s", out)
	}

	for _, site := range s.fi.sites {
		if site.form != formObserve {
			site.demoted = "left out"
		}
	}

	if out := render(); out != string(s.fi.src) {
		t.Errorf("a point with no mutant switched is written:\n%s", out)
	}
}

// The sort is not stable, so the order of two sites of the same bytes must not
// be left to it.
func TestAssignIDs_PutsAPointAroundTheSiteOfTheSameCode(t *testing.T) {
	t.Parallel()

	fi := &fileInfo{sites: []*site{{end: 1, form: formArith}, {end: 1, form: formObserve}}}
	b := &builder{files: []*fileInfo{fi}}

	b.assignIDs()

	if fi.sites[0].form != formObserve {
		t.Error("the site goes around its point")
	}
}

func TestSiteCompared_LeavesOutWhatIsNotSwitched(t *testing.T) {
	t.Parallel()

	live := &site{}
	s := &site{obs: []observed{{index: 0}, {index: 1, site: &site{demoted: "why"}}, {index: 2, site: live}}}

	if got := s.compared(); len(got) != 1 || got[0].index != 2 {
		t.Errorf("compared() = %v, want the mutant at index 2 only", got)
	}
}

func TestDropObservations(t *testing.T) {
	t.Parallel()

	point := &site{form: formObserve}
	watching := &site{form: formArith, watch: []watched{{id: 1}}}
	plain := &site{form: formArith}

	if dropObservations(map[*site]string{plain: "why"}) || plain.demoted != "" {
		t.Error("a site that compares nothing has nothing to drop")
	}

	if !dropObservations(map[*site]string{point: "why"}) || point.demoted != "why" {
		t.Errorf("a point is not dropped: %q", point.demoted)
	}

	if !dropObservations(map[*site]string{watching: "why"}) || watching.demoted != "" || watching.watch != nil {
		t.Errorf("a comparing site must stay and compare nothing: %q %v", watching.demoted, watching.watch)
	}
}

func TestFaults_ByImport(t *testing.T) {
	t.Parallel()

	for path, want := range map[string]bool{"unsafe": true, "C": true, "fmt": false, "Abc": false, "zzz": false} {
		f, err := parser.ParseFile(token.NewFileSet(), "a.go", "package m\n\nimport \""+path+"\"\n", 0)
		if err != nil {
			t.Fatal(err)
		}

		if got := faults([]*ast.File{f}); got != want {
			t.Errorf("faults with import %q = %t, want %t", path, got, want)
		}
	}
}

// TestBuild_TellsTheRuntimeWhatToCompare checks what Build hands over: the
// mutants that are compared, in the plan and in the tables of the runtime
// package, which must compile.
func TestBuild_TellsTheRuntimeWhatToCompare(t *testing.T) {
	t.Parallel()

	// The imports are those of the runtime package, which are so at hand to
	// check it with.
	pkg, _, inputs := loadMinimalPackage(t, map[string]string{"a.go": `package m

import (
	_ "os"
	_ "runtime"
	_ "strconv"
	_ "strings"
	_ "sync"
	_ "sync/atomic"
)

func truth() bool { return true }

func Less(a, b int) bool { return a < b }

func Both(f bool) bool { return truth() && f }
`})

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	ids := map[string]int{}
	for _, in := range inputs {
		ids[in.Mutant.Original+" "+in.Mutant.Mutated] = plan.ID[in.Index]
	}

	for _, mutant := range []string{"< <=", "&& left operand", "&& =="} {
		if !plan.Compared[ids[mutant]] {
			t.Errorf("%s is not compared", mutant)
		}
	}

	if plan.Compared[ids["&& right operand"]] {
		t.Error("the right operand alone is compared")
	}

	// The helpers of a site look its mutants up under the first of its IDs.
	lo := ids["&& left operand"]
	for _, mutant := range []string{"&& right operand", "&& false", "&& =="} {
		lo = min(lo, ids[mutant])
	}

	runtime := string(plan.Runtime)

	_, entry, _ := strings.Cut(runtime, fmt.Sprintf("\t%d: {", lo))
	entry, _, _ = strings.Cut(entry, "}")

	for _, mutant := range []string{"&& left operand", "&& =="} {
		if !strings.Contains(","+entry, fmt.Sprintf(",%d,", ids[mutant])) {
			t.Errorf("%s is not watched at %d: %q", mutant, lo, entry)
		}
	}

	for mutant, kind := range map[string]int{"&& left operand": kindLeft, "&& ==": kindCompare} {
		if entry := fmt.Sprintf("\t%d: %d,\n", ids[mutant], kind); !strings.Contains(runtime, entry) {
			t.Errorf("the runtime lacks the kind of %s, %q", mutant, entry)
		}
	}

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "runtime.go", plan.Runtime, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	conf := types.Config{Importer: importerFunc(pkg.Import)}
	if _, err := conf.Check(plan.RuntimeImport, fset, []*ast.File{f}, nil); err != nil {
		t.Errorf("the runtime package does not compile: %v", err)
	}
}
