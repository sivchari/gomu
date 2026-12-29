package gomu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

const hintSource = `package kinds

import (
	"errors"
	"fmt"
)

func Rel(v, max int, a, b bool, p *int) bool {
	_ = v < max
	_ = p == nil
	_ = v == max
	return a && b || (a || b)
}

func Length(xs []int) bool {
	_ = len(xs[1:]) <= 0
	return len(xs[1:]) < 0
}

func Arith(x, y int) int {
	x += y
	x++
	return x*2 + (y &^ 3) - -x
}

func Gate(a int) {
	if a > 5 {
		fmt.Println("big")
		fmt.Println("more")
	}

	for a < 10 {
		a++
		break
	}
}

func Ret(n int, e error) (int, string, error) {
	if e != nil {
		return n, "x", e
	}

	return 0, "", errors.New("boom")
}

func Flag() bool {
	return true
}

func Sw(k string) int {
	var r int

	switch k {
	case "x":
		r = 1
		r++
	default:
		r = 2
	}

	return r
}

func Neg(a, b int) bool {
	return !(a >= b)
}

func LongNames(someVeryLongOperandNameThatGoesOnAndOnForever, limit int) bool {
	return someVeryLongOperandNameThatGoesOnAndOnForever < limit
}
`

// hintMutants generates the mutants of hintSource and returns them with it.
func hintMutants(t *testing.T) ([]byte, []mutation.Mutant) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "kinds.go")

	if err := os.WriteFile(path, []byte(hintSource), 0o600); err != nil {
		t.Fatal(err)
	}

	engine, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	engine.SetRoot(dir)

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatal(err)
	}

	return []byte(hintSource), mutants
}

// pick returns the mutant of the given type whose node reads nodeText, whose
// Original is original and, if mutated is not "", whose Mutated is mutated.
// For an ungenerated replacement it uses a mutant of the same node.
func pick(t *testing.T, src []byte, mutants []mutation.Mutant, typ, nodeText, original, mutated string) mutation.Mutant {
	t.Helper()

	var base *mutation.Mutant

	for i, m := range mutants {
		if m.Type != typ || m.Original != original || string(src[m.StartOffset:m.EndOffset]) != nodeText {
			continue
		}

		if m.Mutated == mutated || mutated == "" {
			return m
		}

		if base == nil {
			base = &mutants[i]
		}
	}

	if base == nil {
		t.Fatalf("no %s mutant of %q with original %q", typ, nodeText, original)
	}

	m := *base
	m.Mutated = mutated

	return m
}

func TestHintFor(t *testing.T) {
	src, mutants := hintMutants(t)

	tests := []struct {
		name                    string
		typ, node, orig, mut    string
		function                string
		wantChange, wantMissing string
	}{
		// Relational, ordered operands: the cases are less, equal, greater.
		{"ordered <=", "conditional_binary", "v < max", "<", "<=", "Rel",
			"`v < max` became `v <= max`.", "a test where v == max (expects false)."},
		{"ordered !=", "conditional_binary", "v < max", "<", "!=", "Rel",
			"`v < max` became `v != max`.", "a test where v > max (expects false)."},
		{"ordered >", "conditional_binary", "v < max", "<", ">", "Rel",
			"`v < max` became `v > max`.", "a test where v < max (expects true), or where v > max (expects false)."},
		{"ordered ==", "conditional_binary", "v < max", "<", "==", "Rel",
			"`v < max` became `v == max`.", "a test where v < max (expects true), or where v == max (expects false)."},
		{"ordered false", "conditional_binary", "v < max", "<", "false", "Rel",
			"`v < max` became `false`.", "a test where v < max (expects true)."},
		{"ordered true", "conditional_binary", "v < max", "<", "true", "Rel",
			"`v < max` became `true`.", "a test where v == max (expects false), or where v > max (expects false)."},
		{"equivalent result with omitted evaluation", "conditional_binary", "len(xs[1:]) < 0", "<", "false", "Length",
			"`len(xs[1:]) < 0` became `false`.", "a test that observes a side effect or panic when the original operands are evaluated."},
		{"equivalent result with the same operands", "conditional_binary", "len(xs[1:]) <= 0", "<=", "==", "Length",
			"`len(xs[1:]) <= 0` became `len(xs[1:]) == 0`.", "no operand values distinguish these results."},
		{"equality to an ordered operator", "conditional_binary", "v == max", "==", "<=", "Rel",
			"`v == max` became `v <= max`.", "a test where v < max (expects false)."},
		// Relational, operands that are only equal or not equal.
		{"unordered !=", "conditional_binary", "p == nil", "==", "!=", "Rel",
			"`p == nil` became `p != nil`.", "a test where p == nil (expects true), or where p != nil (expects false)."},
		{"unordered true", "conditional_binary", "p == nil", "==", "true", "Rel",
			"`p == nil` became `true`.", "a test where p != nil (expects false)."},
		{"unordered false", "conditional_binary", "p == nil", "==", "false", "Rel",
			"`p == nil` became `false`.", "a test where p == nil (expects true)."},
		// Logical: the cases are the truth values of the operands.
		{"&& left operand", "logical_binary", "a && b", "&&", "left operand", "Rel",
			"`a && b` became `a`.", "a test where `a` is true and `b` is false (expects false)."},
		{"&& right operand", "logical_binary", "a && b", "&&", "right operand", "Rel",
			"`a && b` became `b`.", "a test where `a` is false and `b` is true (expects false)."},
		{"&& false", "logical_binary", "a && b", "&&", "false", "Rel",
			"`a && b` became `false`.", "a test where `a` and `b` are both true (expects true)."},
		{"&& ==", "logical_binary", "a && b", "&&", "==", "Rel",
			"`a && b` became `a == b`.", "a test where `a` and `b` are both false (expects false)."},
		{"&& ||", "logical_binary", "a && b", "&&", "||", "Rel",
			"`a && b` became `a || b`.", "a test where `a` is true and `b` is false (expects false), or where `a` is false and `b` is true (expects false)."},
		{"|| left operand", "logical_binary", "a || b", "||", "left operand", "Rel",
			"`a || b` became `a`.", "a test where `a` is false and `b` is true (expects true)."},
		{"|| true", "logical_binary", "a || b", "||", "true", "Rel",
			"`a || b` became `true`.", "a test where `a` and `b` are both false (expects false)."},
		{"|| !=", "logical_binary", "a || b", "||", "!=", "Rel",
			"`a || b` became `a != b`.", "a test where `a` and `b` are both true (expects true)."},
		{"|| &&", "logical_binary", "a || b", "||", "&&", "Rel",
			"`a || b` became `a && b`.", "a test where `a` is true and `b` is false (expects true), or where `a` is false and `b` is true (expects true)."},
		{"negation removed", "logical_not_removal", "!(a >= b)", "!", "", "Neg",
			"`!(a >= b)` became `(a >= b)`.", "no test checks the result of `!(a >= b)`."},
		// Conditions forced to a constant.
		{"branch true", "branch_condition", "if a > 5 {\n\t\tfmt.Println(\"big\")\n\t\tfmt.Println(\"more\")\n\t}", "a > 5", "true", "Gate",
			"the condition `a > 5` is forced to `true`.", "a test where `a > 5` is false (the if body must not run)."},
		{"branch false", "branch_condition", "if a > 5 {\n\t\tfmt.Println(\"big\")\n\t\tfmt.Println(\"more\")\n\t}", "a > 5", "false", "Gate",
			"the condition `a > 5` is forced to `false`.", "a test where `a > 5` is true (the if body must run)."},
		{"loop true", "loop_condition", "for a < 10 {\n\t\ta++\n\t\tbreak\n\t}", "a < 10", "true", "Gate",
			"the loop condition `a < 10` is forced to `true`.", "a test where `a < 10` is false (the loop must stop)."},
		{"loop false", "loop_condition", "for a < 10 {\n\t\ta++\n\t\tbreak\n\t}", "a < 10", "false", "Gate",
			"the loop condition `a < 10` is forced to `false`.", "a test where `a < 10` is true (the loop must run)."},
		// Fixed sentences.
		{"arithmetic", "arithmetic_binary", "x*2", "*", "%", "Arith",
			"`x * 2` became `x % 2`.", "no test checks the value of `x * 2`."},
		{"arithmetic assign", "arithmetic_assign", "x += y", "+=", "-=", "Arith",
			"`x += y` became `x -= y`.", "no test checks the effect of `x += y`."},
		{"increment", "arithmetic_incdec", "x++", "++", "--", "Arith",
			"`x++` became `x--`.", "no test checks the effect of `x++`."},
		{"self assignment", "remove_self_assignments", "x += y", "+=", "=", "Arith",
			"`x += y` became `x = y`.", "no test checks the effect of `x += y`."},
		{"bitwise", "bitwise_binary", "y &^ 3", "&^", "&", "Arith",
			"`y &^ 3` became `y & 3`.", "no test checks the value of `y &^ 3`."},
		{"invert negatives", "invert_negatives", "-x", "-", "+", "Arith",
			"`-x` became `+x`.", "no test checks the sign of `-x`."},
		{"boundary value", "boundary_value", "2", "2", "3", "Arith",
			"the constant `2` became `3`.", "no test depends on the exact value `2` here."},
		{"return zero value", "return_zero_value", "return n, \"x\", e", "\"x\"", "\"\"", "Ret",
			"returns the zero value instead of `\"x\"`.", "no test checks what `Ret` returns."},
		{"return error as nil", "error_nilify", "return n, \"x\", e", "e", "nil", "Ret",
			"returns `nil` instead of the error `e`.", "no test checks that `Ret` returns the error."},
		{"return error as nil in no function", "error_nilify", "return n, \"x\", e", "e", "nil", "",
			"returns `nil` instead of the error `e`.", "no test checks that this function returns the error."},
		{"return bool", "return_bool_literal", "return true", "true", "false", "Flag",
			"`return true` became `return false`.", "no test checks what `Flag` returns."},
		{"expression removal", "expression_removal", "fmt.Println(\"big\")", "fmt.Println(\"big\")", "<removed>", "Gate",
			"`fmt.Println(\"big\")` is removed.", "no test checks the effect of this line."},
		{"statement removal", "statement_removal", "a++", "a++", "<removed>", "Gate",
			"`a++` is removed.", "no test checks the effect of this line."},
		{"assignment removal", "assignment_removal", "r = 1", "r", "<removed>", "Sw",
			"`r = 1` is removed.", "no test checks the effect of this line."},
		{"empty block", "empty_block", "{\n\t\tfmt.Println(\"big\")\n\t\tfmt.Println(\"more\")\n\t}", "{...}", "{}", "Gate",
			"the block is emptied.", "no test notices when this block is skipped."},
		{"case body", "switch_case_body_removal", "case \"x\":\n\t\tr = 1\n\t\tr++", "case \"x\"", "<removed>", "Sw",
			"the body of `case \"x\":` is removed.", "no test reaches `case \"x\":` and checks its effect."},
		{"default body", "switch_case_body_removal", "default:\n\t\tr = 2", "default", "<removed>", "Sw",
			"the body of `default:` is removed.", "no test reaches `default:` and checks its effect."},
		{"string literal", "string_literal", "\"x\"", "\"x\"", "\"\"", "Sw",
			"`\"x\"` became `\"\"`.", "no test checks this string."},
		{"break", "break_continue", "break", "break", "continue", "Gate",
			"`break` became `continue`.", "no test checks the difference between `break` and `continue` here."},
		{"long operands are shortened", "conditional_binary", "someVeryLongOperandNameThatGoesOnAndOnForever < limit", "<", "<=", "LongNames",
			"`someVeryLongOperandNameThatGoesOnAndO... < limit` became `someVeryLongOperandNameThatGoesOnAndO... <= limit`.",
			"a test where someVeryLongOperandNameThatGoesOnAndO... == limit (expects false)."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := pick(t, src, mutants, tt.typ, tt.node, tt.orig, tt.mut)

			got := hintFor(newSourceReader(src), m, tt.function)

			if got.change != tt.wantChange || got.missing != tt.wantMissing {
				t.Errorf("hintFor =\n  change:  %s\n  missing: %s\nwant\n  change:  %s\n  missing: %s", got.change, got.missing, tt.wantChange, tt.wantMissing)
			}
		})
	}
}

func TestHintFor_UnknownKindStatesThePair(t *testing.T) {
	got := hintFor(newSourceReader([]byte(hintSource)), mutation.Mutant{Type: "mystery", Original: "a", Mutated: "b"}, "F")

	if got.change != "`a` became `b`." || got.missing != "no test checks this change." {
		t.Errorf("hintFor = %+v", got)
	}
}

func TestHintFor_UnreadableNodeFallsBackToThePair(t *testing.T) {
	// The offsets point nowhere: the kind is known, the source is not.
	m := mutation.Mutant{Type: "arithmetic_binary", NodeType: "BinaryExpr", StartOffset: 5000, EndOffset: 5010, Original: "*", Mutated: "%"}

	got := hintFor(newSourceReader([]byte(hintSource)), m, "F")

	if got.change != "`*` became `%`." || got.missing != "no test checks this change." {
		t.Errorf("hintFor = %+v", got)
	}
}

func TestShorten(t *testing.T) {
	for in, want := range map[string]string{
		"x":                     "x",
		"a  +\n\tb":             "a + b",
		strings.Repeat("a", 40): strings.Repeat("a", 40),
		strings.Repeat("a", 41): strings.Repeat("a", 37) + "...",
	} {
		if got := shorten(in); got != want {
			t.Errorf("shorten(%q) = %q, want %q", in, got, want)
		}
	}
}
