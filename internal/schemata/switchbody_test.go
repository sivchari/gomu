package schemata

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// switchBodySrc has switch, type switch and select statements whose bodies are
// emptied, in the shapes that may or may not be switched at run time.
const switchBodySrc = `package m

import "fmt"

var Log []string

func note(s string) { Log = append(Log, s) }

func probe(n int) int {
	note(fmt.Sprint("probe", n))

	return n
}

// Plain has a switch with an expression for a tag.
func Plain(n int) {
	switch n {
	case 1:
		note("one")
	case 2:
		note("two")

		fallthrough
	default:
		note("other")
	}

	note("after")
}

// Init has an init statement and a tag that have effects of their own, and case
// expressions that have too.
func Init(n int) {
	switch x := probe(n); probe(x + 1) {
	case probe(7):
		note("seven")
	case probe(8):
		note("eight")
	}
}

// Tagless has a switch without a tag.
func Tagless(n int) {
	switch {
	case n > 2:
		note("big")
	case probe(n) > 1:
		note("two")
	}
}

// Kind has type switches.
func Kind(v any) {
	switch v.(type) {
	case int:
		note("int")
	case string:
		note("string")
	}

	switch x := v.(type) {
	case int:
		note(fmt.Sprint("int", x))
	}
}

// Value has a switch that sets a result and is followed by a return.
func Value(n int) int {
	r := 0

	switch n {
	case 1:
		r = 10
	case 2:
		r = 20
	}

	return r
}

// Ends has a switch that ends a function with a result.
func Ends(n int) int {
	switch {
	case n > 0:
		return 1
	default:
		return 2
	}
}

// Loop leaves a switch by break and continue.
func Loop(xs []int) int {
	sum := 0

	for _, x := range xs {
		switch x {
		case 0:
			continue
		case 1:
			if sum > 100 {
				break
			}

			sum += 10
		}

		sum++
	}

	return sum
}

// Jump leaves a switch by goto.
func Jump(n int) int {
	r := 1

	switch n {
	case 1:
		goto done
	}

	r = 2

done:
	return r
}

// Labeled has a switch that a break names.
func Labeled(n int) int {
	r := 0

outer:
	switch n {
	case 1:
		for i := 0; i < 5; i++ {
			r++

			if i == 2 {
				break outer
			}
		}

		r += 100
	}

	return r
}

// Lit has a switch in a function literal that returns a value.
func Lit(n int) int {
	return func() int {
		r := 0

		switch n {
		case 3:
			r = 30
		}

		return r
	}()
}

// Sel has select statements, which block forever when emptied.
func Sel(ch chan int) int {
	select {
	case v := <-ch:
		return v
	default:
		return -1
	}
}

// Multi has a head that spans lines.
func Multi(n int) int {
	r := 0

	switch probe(
		n) {
	case 1:
		r = 1
	}

	return r + n
}
`

const switchBodyTest = `package m

import (
	"fmt"
	"testing"
)

func out(name string, v ...any) {
	fmt.Println("R:", name, v, Log)

	Log = nil
}

func TestAll(t *testing.T) {
	for _, n := range []int{1, 2, 3} {
		Plain(n)
		out("Plain", n)
	}

	Init(7)
	out("Init7")
	Init(0)
	out("Init0")

	Tagless(3)
	out("Tagless3")
	Tagless(2)
	out("Tagless2")

	Kind(1)
	Kind("a")
	out("Kind")

	out("Value", Value(1), Value(2), Value(3))
	out("Ends", Ends(1), Ends(0))
	out("Loop", Loop([]int{0, 1, 2}), Loop([]int{1, 1}))
	out("Jump", Jump(1), Jump(2))
	out("Labeled", Labeled(1), Labeled(2))
	out("Lit", Lit(3), Lit(4))

	ch := make(chan int, 1)
	ch <- 5
	out("Sel", Sel(ch), Sel(ch))

	out("Multi", Multi(1), Multi(2))
}
`

// TestBuild_SwitchBodiesActLikeTheirOwnBuilds runs every mutant that empties
// the body of a switch or select twice, switched on in the one build and built
// by itself, and compares what the tests print.
func TestBuild_SwitchBodiesActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	res := compareWithOwnBuilds(t, switchBodySrc, switchBodyTest, func(in Input) bool {
		return in.Mutant.Type == typeEmptyBlock
	})

	// The body of every switch is switched, but for the shapes that cannot be.
	f, err := parser.ParseFile(token.NewFileSet(), "a.go", switchBodySrc, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	// bodies maps the offset of the opening brace of each body to the reason
	// its mutant must give, or "".
	bodies := map[int]string{}

	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}

		ast.Inspect(fn, func(n ast.Node) bool {
			var body *ast.BlockStmt

			reason := ""

			switch n := n.(type) {
			case *ast.SwitchStmt:
				body = n.Body
			case *ast.TypeSwitchStmt:
				body = n.Body

				if _, declares := n.Assign.(*ast.AssignStmt); declares {
					reason = "declares a variable"
				}
			case *ast.SelectStmt:
				body = n.Body
			case *ast.LabeledStmt:
				if sw, ok := n.Stmt.(*ast.SwitchStmt); ok {
					bodies[int(sw.Body.Lbrace)-1] = "labeled"
				}
			}

			if body != nil {
				if _, labeled := bodies[int(body.Lbrace)-1]; !labeled {
					bodies[int(body.Lbrace)-1] = reason
				}
			}

			return true
		})
	}

	seen := 0

	for _, in := range res.inputs {
		m := in.Mutant
		if m.Type != typeEmptyBlock || m.NodeType != "BlockStmt" {
			continue
		}

		want, isSwitch := bodies[m.StartOffset]
		if !isSwitch {
			continue
		}

		seen++

		_, switched := res.plan.ID[in.Index]
		reason := res.plan.Fallback[in.Index]

		if (want == "") != switched || !strings.Contains(reason, want) {
			t.Errorf("line %d: switched %v, reason %q, want %q", m.Line, switched, reason, want)
		}
	}

	if seen != 13 {
		t.Errorf("%d switch bodies have a mutant, want 13", seen)
	}
}

// TestBuild_KeepsLinesAroundSwitchBodies checks that the statements after a
// switch, whose head is written twice, are on the lines they were on.
func TestBuild_KeepsLinesAroundSwitchBodies(t *testing.T) {
	t.Parallel()

	_, dir, _, plan := buildPlan(t, map[string]string{"a.go": switchBodySrc})

	path := filepath.Join(dir, "a.go")

	returns := func(src string) []string {
		fset := token.NewFileSet()

		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatalf("the file does not parse: %v\n%s", err, src)
		}

		var got []string

		ast.Inspect(f, func(n ast.Node) bool {
			switch n.(type) {
			case *ast.ReturnStmt, *ast.FuncDecl:
				got = append(got, fmt.Sprintf("%T@%d-%d", n, fset.Position(n.Pos()).Line, fset.Position(n.End()).Line))
			}

			return true
		})

		return got
	}

	// Rewriting adds returns of its own; each one of the original stays put.
	got := returns(string(plan.Files[path]))

	for _, w := range returns(switchBodySrc) {
		if !slices.Contains(got, w) {
			t.Errorf("%s moved:\n%v", w, got)
		}
	}
}
