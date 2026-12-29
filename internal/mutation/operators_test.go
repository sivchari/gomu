package mutation

import (
	"fmt"
	"go/ast"
	"go/parser"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// operatorCase is one expression of the fixture and the mutants it must
// produce: each key is the Mutated value of a mutant, each value the text the
// expression becomes once the mutant is applied.
type operatorCase struct {
	// typ is the Type of the mutants the case is about.
	typ    string
	name   string
	params string
	expr   string
	want   map[string]string
}

// orderedCases covers each relational operator on operands that have an order.
func orderedCases() []operatorCase {
	rows := []struct {
		op     string
		forced string
	}{
		{"<", "false"},
		{"<=", "true"},
		{">", "false"},
		{">=", "true"},
		{"==", "false"},
		{"!=", "true"},
	}

	cases := make([]operatorCase, 0, 24)

	for _, typ := range []string{"int", "uint8", "float64", "string"} {
		for _, row := range rows {
			want := map[string]string{row.forced: row.forced}

			for _, replacement := range rows {
				if replacement.op != row.op {
					want[replacement.op] = "a " + replacement.op + " b"
				}
			}

			cases = append(cases, operatorCase{
				typ:    conditionalBinaryType,
				name:   fmt.Sprintf("%s %s", typ, row.op),
				params: "a, b " + typ,
				expr:   "a " + row.op + " b",
				want:   want,
			})
		}
	}

	return cases
}

// unorderedCases covers == and != on operands that cannot be ordered: the
// ordering operators would not compile.
func unorderedCases() []operatorCase {
	cases := make([]operatorCase, 0, 28)

	for _, typ := range []string{"bool", "*int", "any", "error", "shape", "chan int", "pt", "[2]int"} {
		cases = append(cases,
			operatorCase{
				typ: conditionalBinaryType, name: typ + " ==", params: "a, b " + typ, expr: "a == b",
				want: map[string]string{"false": "false", "true": "true", "!=": "a != b"},
			},
			operatorCase{
				typ: conditionalBinaryType, name: typ + " !=", params: "a, b " + typ, expr: "a != b",
				want: map[string]string{"true": "true", "false": "false", "==": "a == b"},
			},
		)
	}

	for _, typ := range []string{"*int", "error", "shape", "[]int", "map[string]int", "func()"} {
		cases = append(cases,
			operatorCase{
				typ: conditionalBinaryType, name: typ + " == nil", params: "a " + typ, expr: "a == nil",
				want: map[string]string{"false": "false", "true": "true", "!=": "a != nil"},
			},
			operatorCase{
				typ: conditionalBinaryType, name: typ + " != nil", params: "a " + typ, expr: "a != nil",
				want: map[string]string{"true": "true", "false": "false", "==": "a == nil"},
			},
		)
	}

	return cases
}

// logicalCases covers && and || on booleans.
func logicalCases() []operatorCase {
	return []operatorCase{
		{
			typ: logicalBinaryType, name: "&&", params: "a, b bool", expr: "a && b",
			want: map[string]string{
				logicalLeftOperand: "a", logicalRightOperand: "b", "false": "false", "==": "a == b", "||": "a || b",
			},
		},
		{
			typ: logicalBinaryType, name: "||", params: "a, b bool", expr: "a || b",
			want: map[string]string{
				logicalLeftOperand: "a", logicalRightOperand: "b", "true": "true", "!=": "a != b", "&&": "a && b",
			},
		},
		{
			// The operands are comparisons: the result is still read as
			// (a < b) == (c < d), not a < (b == c) < d.
			typ: logicalBinaryType, name: "&& of comparisons", params: "a, b, c, d int", expr: "a < b && c < d",
			want: map[string]string{
				logicalLeftOperand: "a < b", logicalRightOperand: "c < d", "false": "false", "==": "a < b == (c < d)", "||": "a < b || c < d",
			},
		},
		{
			typ: logicalBinaryType, name: "|| of comparisons", params: "a, b, c, d int", expr: "a < b || c < d",
			want: map[string]string{
				logicalLeftOperand: "a < b", logicalRightOperand: "c < d", "true": "true", "!=": "a < b != (c < d)", "&&": "a < b && c < d",
			},
		},
	}
}

// operatorFixture writes one function per case into a module and returns the
// path of its only file and the line each case's expression is on.
func operatorFixture(t *testing.T, cases []operatorCase) (string, []int) {
	t.Helper()

	var (
		src   strings.Builder
		lines = make([]int, len(cases))
	)

	src.WriteString("package m\n\ntype shape interface{ area() float64 }\n\ntype pt struct{ x, y int }\n")

	line := 5

	for i, c := range cases {
		fmt.Fprintf(&src, "\nfunc f%d(%s) {\n\t_ = %s\n}\n", i, c.params, c.expr)

		line += 4
		lines[i] = line - 1
	}

	dir := t.TempDir()

	for name, content := range map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.21\n",
		"m.go":   src.String(),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	return filepath.Join(dir, "m.go"), lines
}

// operatorMutants returns the relational and logical mutants of each case, by
// the Mutated value.
func operatorMutants(t *testing.T, path string, cases []operatorCase, lines []int) []map[string]Mutant {
	t.Helper()

	engine, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatalf("GenerateMutants: %v", err)
	}

	out := make([]map[string]Mutant, len(lines))
	for i := range out {
		out[i] = map[string]Mutant{}
	}

	for _, m := range mutants {
		i := slices.Index(lines, m.Line)
		if i < 0 || m.Type != cases[i].typ {
			continue
		}

		if _, dup := out[i][m.Mutated]; dup {
			t.Errorf("line %d: %q is generated twice", m.Line, m.Mutated)
		}

		out[i][m.Mutated] = m
	}

	return out
}

func keysOf(m map[string]Mutant) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	return keys
}

// TestOperators_Sets checks the configured operators after type checking.
func TestOperators_Sets(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	t.Parallel()

	var cases []operatorCase

	cases = append(cases, orderedCases()...)
	cases = append(cases, unorderedCases()...)
	cases = append(cases, logicalCases()...)

	path, lines := operatorFixture(t, cases)
	got := operatorMutants(t, path, cases, lines)

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var want []string
			for k := range c.want {
				want = append(want, k)
			}

			slices.Sort(want)

			if have := keysOf(got[i]); !slices.Equal(have, want) {
				t.Errorf("%s: mutants %q, want %q", c.expr, have, want)
			}
		})
	}
}

// TestOperators_Apply applies each mutant and
// checks the expression it leaves behind, with both ways of writing it out.
func TestOperators_Apply(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	t.Parallel()

	var cases []operatorCase

	cases = append(cases, orderedCases()...)
	cases = append(cases, unorderedCases()...)
	cases = append(cases, logicalCases()...)

	path, lines := operatorFixture(t, cases)
	got := operatorMutants(t, path, cases, lines)

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	for i, c := range cases {
		for mutated, want := range c.want {
			m, ok := got[i][mutated]
			if !ok {
				continue // reported by TestOperators_Sets
			}

			for name, apply := range map[string]func([]byte, string, Mutant) ([]byte, error){
				"whole file":    ApplyMutantToSource,
				"keeping lines": ApplyMutantToSourceKeepingLines,
			} {
				out, err := apply(src, path, m)
				if err != nil {
					t.Errorf("%s -> %s (%s): %v", c.expr, mutated, name, err)

					continue
				}

				if !strings.Contains(string(out), "\t_ = "+want+"\n") {
					t.Errorf("%s -> %s (%s): want \"_ = %s\" in\n%s", c.expr, mutated, name, want, out)
				}
			}
		}
	}
}

// TestOperators_NoTypeInformation keeps comparison candidates for the compiler to check.
func TestOperators_NoTypeInformation(t *testing.T) {
	t.Parallel()

	tc := NewTypeChecker(nil)

	node := mustParseBinary(t, "a == b")

	for mutated, want := range map[string]bool{"false": true, "true": true, "<=": true, ">=": true} {
		m := Mutant{Type: conditionalBinaryType, Original: "==", Mutated: mutated}

		if got := tc.IsValidMutation(node, m); got != want {
			t.Errorf("== -> %s without type information: valid = %v, want %v", mutated, got, want)
		}
	}
}

// TestOperators_MergesWithBranchCondition checks that "if a < b"
// becoming "if false" is one mutant, not one of the conditional mutator and
// one of the branch mutator.
func TestOperators_MergesWithBranchCondition(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	t.Parallel()

	dir := t.TempDir()

	src := "package m\n\nfunc f(a, b int) int {\n\tif a < b {\n\t\treturn 1\n\t} else {\n\t\treturn 0\n\t}\n}\n"

	for name, content := range map[string]string{"go.mod": "module example.com/m\n\ngo 1.21\n", "m.go": src} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	engine, err := New()
	if err != nil {
		t.Fatal(err)
	}

	mutants, err := engine.GenerateMutants(filepath.Join(dir, "m.go"))
	if err != nil {
		t.Fatal(err)
	}

	forcedFalse := 0

	for _, m := range mutants {
		if m.Line != 4 || m.Mutated != "false" {
			continue
		}

		forcedFalse++

		if !slices.Contains(m.AllMutators(), "conditional") || !slices.Contains(m.AllMutators(), "branch") {
			t.Errorf("if a < b -> false is made by %v, want branch and conditional", m.AllMutators())
		}
	}

	if forcedFalse != 1 {
		t.Errorf("if a < b -> false is %d mutants, want 1", forcedFalse)
	}
}

func mustParseBinary(t *testing.T, src string) *ast.BinaryExpr {
	t.Helper()

	expr, err := parser.ParseExpr(src)
	if err != nil {
		t.Fatalf("ParseExpr(%q): %v", src, err)
	}

	be, ok := expr.(*ast.BinaryExpr)
	if !ok {
		t.Fatalf("%q is a %T, want *ast.BinaryExpr", src, expr)
	}

	return be
}
