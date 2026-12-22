package schemata

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

const (
	loopFile   = "a.go"
	noLoopFile = "b.go"
)

// loopsAfterADirective counts the line directives of src and the loops that
// follow the first of them.
func loopsAfterADirective(t *testing.T, name string, src []byte) (directives, tainted int) {
	t.Helper()

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, name, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("the rewritten file does not parse: %v\n%s", err, src)
	}

	first := -1

	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if strings.HasPrefix(c.Text, "//line ") || strings.HasPrefix(c.Text, "/*line ") {
				directives++

				if off := fset.Position(c.Pos()).Offset; first < 0 {
					first = off
				}
			}
		}
	}

	ast.Inspect(f, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			if first >= 0 && fset.Position(n.Pos()).Offset > first {
				tainted++
			}
		}

		return true
	})

	return directives, tainted
}

// loopVarSrc has sites that span several lines, and loops after them.
const loopVarSrc = linesSrc + `
func Keep(n int) []func() int {
	var fs []func() int

	for i := 0; i < n; i++ {
		fs = append(fs, func() int { return i })
	}

	for _, x := range []int{1, 2} {
		fs = append(fs, func() int { return x })
	}

	return fs
}
`

// constrainedSrc is a file of Go 1.21, which has the loop variables of the
// older language even in a module of Go 1.22.
const constrainedSrc = "//go:build go1.21\n\n" + loopVarSrc

// buggyCompiler gives the loops after a line directive per-iteration variables.
const buggyCompiler = "go1.26.0"

// buildWithCompiler is buildPlan for a package that the go command of version
// compiler builds.
func buildWithCompiler(t *testing.T, compiler string, files map[string]string) (string, []Input, *Plan) {
	t.Helper()

	pkg, dir, inputs := loadPackage(t, files)
	pkg.Compiler = compiler

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatal(err)
	}

	return dir, inputs, plan
}

// TestBuild_NoLoopFollowsALineDirectiveBefore122 checks that no rewritten file
// has a loop after a line directive where the loop must keep one variable for
// all iterations. A compiler that has the position of the loop only as one
// the directive started takes the language version of the file for the newest,
// and so gives each iteration a variable of its own, which no source with
// the same meaning does. The rewrite keeps the number of lines, so there is
// no directive at all and no mutant is left out for one.
func TestBuild_NoLoopFollowsALineDirectiveBefore122(t *testing.T) {
	for _, tc := range []struct {
		name, goMod, src string
	}{
		{"go1.12", "module example.com/m\n\ngo 1.12\n", loopVarSrc},
		{"go1.17", "module example.com/m\n\ngo 1.17\n", loopVarSrc},
		{"go1.21", "module example.com/m\n\ngo 1.21\n", loopVarSrc},
		{"no directive", "module example.com/m\n", loopVarSrc},
		{"go1.22 file of go1.21", testGoMod, constrainedSrc},
		{"go1.22", testGoMod, loopVarSrc},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, plan := buildWithCompiler(t, buggyCompiler, map[string]string{loopFile: tc.src, "go.mod": tc.goMod})

			out, ok := plan.Files[filepath.Join(dir, loopFile)]
			if !ok {
				t.Fatal("the file was not rewritten")
			}

			if directives, _ := loopsAfterADirective(t, loopFile, out); directives != 0 {
				t.Errorf("%d line directives, want none:\n%s", directives, out)
			}

			if want, got := strings.Count(tc.src, "\n"), strings.Count(string(out), "\n"); want != got {
				t.Errorf("the rewrite has %d lines, want %d:\n%s", got, want, out)
			}

			for _, reason := range plan.Fallback {
				if reason == lineDirectiveReason {
					t.Errorf("a mutant is left out for a line directive:\n%s", out)
				}
			}
		})
	}
}

// TestBuild_OldModuleHeaderNeedsNoLineDirective checks that the build line a
// module older than Go 1.18 needs is made up for by the two lines of white
// space after the package clause, so that no line moves and no directive is
// written.
func TestBuild_OldModuleHeaderNeedsNoLineDirective(t *testing.T) {
	const src = "// Package m is old.\npackage m\n\nimport \"fmt\"\n\nfunc Sum(a, b int) int {\n\tfmt.Print()\n\n\treturn a + b\n}\n"

	_, dir, _, plan := buildPlan(t, map[string]string{"a.go": src, "go.mod": "module example.com/m\n\ngo 1.12\n"})

	out := string(plan.Files[filepath.Join(dir, "a.go")])

	if directives, _ := loopsAfterADirective(t, "a.go", []byte(out)); directives != 0 {
		t.Errorf("the header needs no line directive:\n%s", out)
	}

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "a.go", out, parser.ParseComments)
	if err != nil {
		t.Fatalf("the rewritten file does not parse: %v\n%s", err, out)
	}

	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if got, want := fset.Position(d.Pos()).Line, lineOf(t, src, "func Sum"); got != want {
				t.Errorf("func Sum is on line %d, want %d:\n%s", got, want, out)
			}
		case *ast.GenDecl:
			spec, ok := d.Specs[0].(*ast.ImportSpec)
			if !ok || !strings.Contains(src, "import "+spec.Path.Value) {
				continue
			}

			if got, want := fset.Position(d.Pos()).Line, lineOf(t, src, "import"); got != want {
				t.Errorf("the import is on line %d, want %d:\n%s", got, want, out)
			}
		}
	}
}

// TestBuild_OldModuleFileWithNoRoomForTheHeader checks that a file that has no
// two newlines to spare after its package clause, and loops that must keep their
// variables, is not rewritten, while the same file without a loop is.
func TestBuild_OldModuleFileWithNoRoomForTheHeader(t *testing.T) {
	const (
		withLoop = "package m // old\nfunc Sum(a, b int) int {\n\tfor i := 0; i < 2; i++ {\n\t\ta += b\n\t}\n\n\treturn a + b\n}\n"
		noLoop   = "package m // old\nfunc Diff(a, b int) int {\n\treturn a - b\n}\n"
	)

	pkg, dir, inputs := loadPackage(t, map[string]string{
		loopFile: withLoop, noLoopFile: noLoop, "go.mod": "module example.com/m\n\ngo 1.12\n",
	})

	pkg.Compiler = buggyCompiler

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatal(err)
	}

	var looped, plain int

	for i, in := range inputs {
		_, switched := plan.ID[i]

		switch filepath.Base(in.Path) {
		case loopFile:
			if switched || !strings.Contains(plan.Fallback[i], "line directive") {
				t.Errorf("a file with a loop and no room for the header: switched %v, reason %q", switched, plan.Fallback[i])
			}

			looped++
		case noLoopFile:
			if !switched {
				t.Errorf("a file with no loop is switched: %q", plan.Fallback[i])
			}

			plain++
		}
	}

	if looped == 0 || plain == 0 {
		t.Fatalf("the mutants are missing: %d with a loop, %d without", looped, plain)
	}

	if _, ok := plan.Files[filepath.Join(dir, loopFile)]; ok {
		t.Error("the file with the loop must not be rewritten")
	}

	out := plan.Files[filepath.Join(dir, noLoopFile)]
	if !strings.HasPrefix(string(out), "//go:build go1.18\n\n//line :1\npackage m;") {
		t.Errorf("a file with no loop gets the header with the directive:\n%s", out)
	}
}

const loopVarTest = `package m

import "testing"

func TestKeep(t *testing.T) {
	var got []int

	for _, f := range Keep(3) {
		got = append(got, f())
	}

	if want := []int{3, 3, 3, 2, 2}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] || got[4] != want[4] {
		t.Fatalf("closures saw %v, want %v", got, want)
	}
}
`

// TestBuild_LoopsOfAnOldModuleKeepTheirVariables builds and runs the rewrite of
// modules older than Go 1.22 with no mutant on, and checks that the closures
// in their loops see the one variable that the loops have there, which the
// original does.
func TestBuild_LoopsOfAnOldModuleKeepTheirVariables(t *testing.T) {
	for name, goMod := range map[string]string{
		"go1.12": "module example.com/m\n\ngo 1.12\n",
		"go1.21": "module example.com/m\n\ngo 1.21\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, dir, _, plan := buildPlan(t, map[string]string{"a.go": loopVarSrc, "a_test.go": loopVarTest, "go.mod": goMod})
			install(t, plan)

			bin := compileTests(t, dir)

			if out, ok := runActive(t, plan, bin, dir, 0); !ok {
				t.Errorf("the rewritten module does not behave like the original:\n%s", out)
			}
		})
	}
}

// TestBuild_AFixedCompilerNeedsNoRuleForLoops checks that no mutant of an old
// module is left out for its loops where the compiler reads the version of a
// loop from its file, even in a file that has no line for the header.
// TestBuild_LoopsOfAnOldModuleKeepTheirVariables runs such a rewrite.
func TestBuild_AFixedCompilerNeedsNoRuleForLoops(t *testing.T) {
	const src = "package m // no room for a header\n" +
		"func Sum(a, b int) int {\n\tfor i := 0; i < 2; i++ {\n\t\ta += b\n\t}\n\n\treturn a + b\n}\n"

	_, _, plan := buildWithCompiler(t, "go1.26.3", map[string]string{loopFile: src, "go.mod": "module example.com/m\n\ngo 1.12\n"})

	if len(plan.ID) == 0 {
		t.Fatal("no mutant is switched")
	}

	for _, reason := range plan.Fallback {
		if reason == lineDirectiveReason {
			t.Errorf("a mutant is left out for a compiler bug that is fixed: %q", reason)
		}
	}
}

// TestBuild_OldModuleHeaderTakesACommentLine checks that a file with no two
// newlines to spare after its package clause, and loops that must keep their
// variables, is switched by giving a comment line of its header to the build
// line, which moves nothing.
func TestBuild_OldModuleHeaderTakesACommentLine(t *testing.T) {
	const src = "/*\nA block comment is left alone.\n// this line is inside it\n*/\n\n" +
		"package m // old\nfunc Sum(a, b int) int {\n\tfor i := 0; i < 2; i++ {\n\t\ta += b\n\t}\n\n\treturn a + b\n}\n"

	dir, _, plan := buildWithCompiler(t, buggyCompiler, map[string]string{loopFile: src, "go.mod": "module example.com/m\n\ngo 1.12\n"})

	out := string(plan.Files[filepath.Join(dir, loopFile)])
	if !strings.HasPrefix(out, "/*\nA block comment is left alone.\n// this line is inside it\n*/\n//go:build go1.18\npackage m;") {
		t.Errorf("the build line takes the place of the blank line:\n%s", out)
	}

	if directives, _ := loopsAfterADirective(t, loopFile, []byte(out)); directives != 0 {
		t.Errorf("the header needs no line directive:\n%s", out)
	}

	install(t, plan)
	compileTests(t, dir)
}

// multiLineSrc has mutated expressions and statements that span several lines
// in every form that writes its parts apart or twice.
const multiLineSrc = `package m

func Any(a, b, c int) bool {
	return a > 0 ||
		b > 0 ||
		c > 0
}

func Sum(xs []int, i int) int {
	t := 0
	for _, x := range xs {
		t += x *
			2
	}

	xs[i%
		len(xs)]++

	return t +
		xs[0]
}

func Pick(a, b int) (int, bool) {
	switch x := a +
		b; {
	case x > 0 &&
		a > 0:
		return x -
				1,
			a > b ||
				b > 2
	}

	return 0,
		false
}

func Loops(n int) []int {
	var fs []func() int

	for i := 0; i < n &&
		i < 4; i += 1 {
		fs = append(fs, func() int { return i })
	}

	out := []int{}
	for _, f := range fs {
		out = append(out, f())
	}

	return out
}
`

const multiLineTest = `package m

import (
	"fmt"
	"testing"
)

func out(name string, f func() interface{}) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Println("R:", name, "panic", r)
		}
	}()

	fmt.Println("R:", name, f())
}

func TestAll(t *testing.T) {
	out("any", func() interface{} { return fmt.Sprint(Any(1, 0, 0), Any(0, 1, 0), Any(0, 0, 1), Any(0, 0, 0)) })
	out("sum", func() interface{} { xs := []int{1, 2, 3}; return fmt.Sprint(Sum(xs, 4), xs) })
	out("pick", func() interface{} { a, b := Pick(3, 1); c, d := Pick(1, 5); e, f := Pick(-1, 0); return fmt.Sprint(a, b, c, d, e, f) })
	out("loops", func() interface{} { return Loops(6) })
}
`

// TestBuild_MultiLineSitesKeepTheirLinesAndActLikeTheirOwnBuilds runs every
// mutant of sites that span lines in the one build and built by itself, in a
// module older than Go 1.22 whose compiler cannot take a line directive, and
// checks that the rewrite has the lines of the original.
func TestBuild_MultiLineSitesKeepTheirLinesAndActLikeTheirOwnBuilds(t *testing.T) {
	dir, inputs, plan := buildWithCompiler(t, buggyCompiler, map[string]string{
		loopFile: multiLineSrc, "a_test.go": multiLineTest, "go.mod": "module example.com/m\n\ngo 1.12\n",
	})

	out := string(plan.Files[filepath.Join(dir, loopFile)])
	if want, got := strings.Count(multiLineSrc, "\n"), strings.Count(out, "\n"); want != got {
		t.Errorf("the rewrite has %d lines, want %d:\n%s", got, want, out)
	}

	if directives, _ := loopsAfterADirective(t, loopFile, []byte(out)); directives != 0 {
		t.Errorf("%d line directives, want none:\n%s", directives, out)
	}

	res := comparePlan(t, multiLineSrc, dir, inputs, plan, func(Input) bool { return true })
	if len(res.switched) == 0 {
		t.Fatal("no mutant was switched")
	}
}
