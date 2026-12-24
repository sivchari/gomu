package schemata

import (
	"strings"
	"testing"
)

// constExprSrc has the constant expressions whose mutants are switched in place, and
// the shapes of them that must stay constants.
const constExprSrc = `package m

import (
	"fmt"
	"strconv"
	"time"
)

// zero and the like keep literals out of the bodies, so that the mutants are the
// expressions.
var zero, one, two, three = 0, 1, 2, 3

type Level int

type Bits uint8

// Expr has case values that are constant expressions.
func Expr(i int, d time.Duration) int {
	switch i {
	case 2 * 3:
		return one
	case -1:
		return two
	}

	switch d {
	case 2 * time.Second:
		return three
	}

	return zero
}

// Float prints the float32 with the precision that means all of its digits.
func Float(f float32) string {
	return strconv.FormatFloat(float64(f), 'g', -1, 32)
}

// typed shows the type and the value of v.
func typed(v any) string { return fmt.Sprintf("%T:%v", v, v) }

// Args passes constant expressions as interface values, whose type is the
// default type of the constant.
func Args() []string {
	return []string{typed(2 * 3), typed('a' + 1), typed("a" + "b"), typed(1.5 * 2), typed(7 / 2)}
}

// Locals has constant expressions that take the type of their context.
func Locals() (int, float64, float32, time.Duration, Level, Bits, string) {
	x := 4 * 8

	var half float64 = 1 / 2

	var third float32 = 10 / 4.0

	var d time.Duration = 5 * time.Second

	var l Level = Level(3) + 1

	var b Bits = 1<<2 | 1

	s := "ab" + "cd"

	return x, half, third, d, l, b, s
}

// Ret returns constant expressions.
func Ret() (int, string) {
	return 6 / 2, "x" + "y"
}

// Operand has constant expressions as operands of other expressions.
func Operand(x int, f float32, b Bits) (int, float32, Bits, bool) {
	return x + (2 * 3), f * (2 * 3), b &^ (1<<1 | 1), x == 4+1
}

// Calls has constant expressions as arguments of calls.
func Calls(s []int) ([]int, int) {
	s = append(s, 1+2)
	k := map[int]string{1 + 1: "a"}

	return s, len(k)
}

// K is a constant, which must stay one.
const K = 2 * 3

// Arr has an array length.
var Arr [K + 1]int

// Idx has an array literal whose indexes must stay constants.
func Idx() int {
	a := [...]string{1 + 1: "two"}

	return len(a)
}

// Cond has a condition that is a constant, untyped boolean.
func Cond() int {
	if 1+1 == 2 {
		return 1
	}

	return 0
}

// Shift has constant shift counts.
func Shift(x int) int {
	return x << (1 + 2)
}

// Half shifts by a literal count, which is converted to uint.
func Half(x int, n uint8) int {
	x >>= 1

	return x>>1 + int(n>>1)
}

// Local has a constant of its own.
func Local() int {
	const c = 4 + 4

	return c
}

// T has a struct tag.
type T struct {
	A int ` + "`json:\"a\"`" + `
}
`

const constExprTest = `package m

import (
	"fmt"
	"testing"
	"time"
)

func out(name string, v ...any) {
	fmt.Println("R:", name, v)
}

func TestAll(t *testing.T) {
	out("Expr", Expr(6, 0), Expr(-1, 0), Expr(0, 2*time.Second), Expr(0, 0))
	out("Float", Float(0.1), Float(3))
	out("Args", fmt.Sprint(Args()))
	out("Locals", fmt.Sprint(Locals()))
	out("Ret", fmt.Sprint(Ret()))
	out("Operand", fmt.Sprint(Operand(1, 2, 255)), fmt.Sprint(Operand(4, 2, 0)))
		out("Calls", fmt.Sprint(Calls(nil)))
	out("Half", Half(100, 6))
	out("Idx", Idx(), len(Arr), K)
	out("Cond", Cond(), Shift(1), Local(), T{A: 1})
}
`

// constExprTypes are the mutant types of constant expressions.
var constExprTypes = map[string]bool{
	typeArithBinary: true, typeBitBinary: true, typeInvertNeg: true,
	typeStringLit: true, typeBoundary: true,
}

// TestBuild_ConstantExpressionsActLikeTheirOwnBuilds runs every mutant of a
// constant expression twice, switched on in the one
// build and built by itself, and compares what the tests print.
func TestBuild_ConstantExpressionsActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	vars := lineOf(t, constExprSrc, "var zero, one")

	res := compareWithOwnBuilds(t, constExprSrc, constExprTest, func(in Input) bool {
		return constExprTypes[in.Mutant.Type] && in.Mutant.Line != vars
	})

	// The shapes that are switched in place.
	for _, tc := range []struct{ needle, original, mutated string }{
		{"case 2 * 3:", "*", "+"},
		{"case 2 * 3:", "2", "3"},
		{"case 2 * time.Second:", "*", "/"},
		{"case -1:", "-", "+"},
		{"case -1:", "1", "2"},
		{"strconv.FormatFloat(float64(f), 'g', -1, 32)", "-", "+"},
		{"strconv.FormatFloat(float64(f), 'g', -1, 32)", "1", "2"},
		{"x := 4 * 8", "*", "+"},
		{"var half float64 = 1 / 2", "/", "*"},
		{"var third float32 = 10 / 4.0", "/", "*"},
		{"var d time.Duration = 5 * time.Second", "*", "/"},
		{"var d time.Duration = 5 * time.Second", "5", "6"},
		{"var l Level = Level(3) + 1", "+", "-"},
		{"var l Level = Level(3) + 1", "3", "4"},
		{"var b Bits = 1<<2 | 1", "<<", ">>"},
		{"var b Bits = 1<<2 | 1", "|", "&"},
		{`s := "ab" + "cd"`, `"ab"`, `""`},
		{`return 6 / 2, "x" + "y"`, "/", "*"},
		{`return 6 / 2, "x" + "y"`, `"y"`, `""`},
		{"return x + (2 * 3), f * (2 * 3)", "*", "+"},
		{"x == 4+1", "+", "-"},
		{"s = append(s, 1+2)", "+", "-"},
		{"k := map[int]string{1 + 1:", "+", "-"},
		{"typed(7 / 2)", "/", "*"},
		{"return x>>1 + int(n>>1)", "1", "0"},
	} {
		line := lineOf(t, constExprSrc, tc.needle)

		reason, found := reasonAt(res.plan, res.inputs, line, tc.original, tc.mutated)
		if !found {
			t.Errorf("%s: no mutant %s -> %s", tc.needle, tc.original, tc.mutated)

			continue
		}

		if reason != "" {
			t.Errorf("%s: %s -> %s is built on its own: %s", tc.needle, tc.original, tc.mutated, reason)
		}
	}

	// The shapes that must stay constants, and why.
	for _, tc := range []struct{ needle, original, mutated, reason string }{
		{"const K = 2 * 3", "*", "+", "constant expression"},
		{"var Arr [K + 1]int", "+", "-", "constant expression"},
		{"a := [...]string{1 + 1:", "+", "-", "constant expression"},
		{"if 1+1 == 2 {", "+", "-", "constant expression"},
		{"return x << (1 + 2)", "+", "-", "constant expression"},
		{"const c = 4 + 4", "+", "-", "constant expression"},
		{"A int ", "`json:\"a\"`", `""`, "struct tag"},
		{"x >>= 1", "1", "2", "type of the literal"},
	} {
		line := lineOf(t, constExprSrc, tc.needle)

		reason, found := reasonAt(res.plan, res.inputs, line, tc.original, tc.mutated)
		if !found {
			t.Errorf("%s: no mutant %s -> %s", tc.needle, tc.original, tc.mutated)

			continue
		}

		if !strings.Contains(reason, tc.reason) {
			t.Errorf("%s: %s -> %s: reason %q, want one containing %q", tc.needle, tc.original, tc.mutated, reason, tc.reason)
		}
	}
}
