package schemata

import (
	"fmt"
	"strings"
	"testing"
)

// chainFn is the function of the fixture with two && in it.
const chainFn = "Chain"

const minimalSrc = `package m

var calls [3]int

var ptrs [3]*int

func init() {
	for i := range ptrs {
		ptrs[i] = new(int)
	}
}

func v(i, x int) bool { calls[i]++; return x != 0 }

func n(i, x int) int { calls[i]++; return x }

func And(a, b int) bool { return v(0, a) && v(1, b) }

func Or(a, b int) bool { return v(0, a) || v(1, b) }

func Chain(a, b, c int) bool { return v(0, a) && v(1, b) && v(2, c) }

func Lt(a, b int) bool { return n(0, a) < n(1, b) }

func Le(a, b int) bool { return n(0, a) <= n(1, b) }

func Eq(a, b int) bool { return n(0, a) == n(1, b) }

func Ne(a, b int) bool { return n(0, a) != n(1, b) }

func BoolEq(a, b int) bool { return v(0, a) == v(1, b) }

type flag bool

func Named(a, b flag) flag { return a && b }

func PtrEq(a, b int) bool { return ptrs[a] == ptrs[b] }

func NilNe(a, b int) bool {
	p := ptrs[a]
	if b == 0 {
		p = nil
	}

	return p != nil
}
`

const minimalTest = `package m

import (
	"fmt"
	"testing"
)

func TestAll(t *testing.T) {
	two := func(name string, f func(a, b int) bool) {
		for a := 0; a < 3; a++ {
			for b := 0; b < 3; b++ {
				calls = [3]int{}
				r := f(a, b)
				fmt.Printf("%s %d %d 0 => %v %d%d%d\n", name, a, b, r, calls[0], calls[1], calls[2])
			}
		}
	}

	two("And", And)
	two("Or", Or)
	two("Lt", Lt)
	two("Le", Le)
	two("Eq", Eq)
	two("Ne", Ne)
	two("BoolEq", BoolEq)
	two("PtrEq", PtrEq)
	two("NilNe", NilNe)

	for a := 0; a < 3; a++ {
		for b := 0; b < 3; b++ {
			for c := 0; c < 3; c++ {
				calls = [3]int{}
				r := Chain(a, b, c)
				fmt.Printf("Chain %d %d %d => %v %d%d%d\n", a, b, c, r, calls[0], calls[1], calls[2])
			}
		}
	}
}
`

// counted is an operand of the oracle: it counts how often it is evaluated.
type counted struct {
	counts *[3]int
}

func (c counted) bool(i, x int) func() bool {
	return func() bool {
		c.counts[i]++

		return x != 0
	}
}

// logic is what the expression x op y evaluates to when the logical mutant
// mut is on ("" for none).
func logic(op, mut string, x, y func() bool) bool {
	switch mut {
	case "":
		if op == "&&" {
			return x() && y()
		}

		return x() || y()
	case litLeft:
		return x()
	case litRight:
		return y()
	case litFalse:
		return false
	case litTrue:
		return true
	case "==":
		return x() == y()
	default: // !=
		return x() != y()
	}
}

// compare is what the comparison a op b of the counted operands evaluates to
// when the mutant mut is on ("" for none).
func compare(op, mut string, counts *[3]int, a, b int) bool {
	switch mut {
	case litFalse:
		return false
	case litTrue:
		return true
	case "":
		mut = op
	}

	counts[0]++
	counts[1]++

	switch mut {
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	case "==":
		return a == b
	default: // !=
		return a != b
	}
}

// expect returns the line the test program prints for function fn with the
// mutant mut on. inner says that, in Chain, the mutant is on the inner &&.
func expect(fn, mut string, inner bool, a, b, c int) string {
	var (
		counts [3]int
		res    bool
		ops    = counted{&counts}
	)

	innerMut, outerMut := "", ""
	if inner {
		innerMut = mut
	} else {
		outerMut = mut
	}

	switch fn {
	case "And":
		res = logic("&&", mut, ops.bool(0, a), ops.bool(1, b))
	case "Or":
		res = logic("||", mut, ops.bool(0, a), ops.bool(1, b))
	case chainFn:
		x := func() bool { return logic("&&", innerMut, ops.bool(0, a), ops.bool(1, b)) }
		res = logic("&&", outerMut, x, ops.bool(2, c))
	case "Lt":
		res = compare("<", mut, &counts, a, b)
	case "Le":
		res = compare("<=", mut, &counts, a, b)
	case "Eq":
		res = compare("==", mut, &counts, a, b)
	case "Ne":
		res = compare("!=", mut, &counts, a, b)
	case "BoolEq":
		switch mut {
		case "":
			res = ops.bool(0, a)() == ops.bool(1, b)()
		default:
			res = mut == litTrue
		}
	case "PtrEq":
		res = a == b
		if mut != "" {
			res = mut == litTrue
		}
	case "NilNe":
		res = b != 0
		if mut != "" {
			res = mut == litTrue
		}
	}

	return fmt.Sprintf("%s %d %d %d => %v %d%d%d", fn, a, b, c, res, counts[0], counts[1], counts[2])
}

// outputLines returns the lines of a run of the test program that report a
// call, by the text before the arrow.
func outputLines(out string) map[string]string {
	lines := map[string]string{}

	for line := range strings.SplitSeq(out, "\n") {
		if key, val, ok := strings.Cut(line, " => "); ok {
			lines[key] = val
		}
	}

	return lines
}

// TestBuild_MinimalOperatorsSwitchAtRunTime runs every mutant of the minimal
// set of && and ||, of the relational operators on ordered operands and of
// == and != on operands that are not ordered, each as the switch built into
// one program: the result and how often each operand ran are those of the
// mutated expression.
func TestBuild_MinimalOperatorsSwitchAtRunTime(t *testing.T) {
	t.Parallel()

	pkg, dir, inputs := loadMinimalPackage(t, map[string]string{"a.go": minimalSrc, "a_test.go": minimalTest})

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	install(t, plan)

	bin := compileTests(t, dir)

	funcs := []string{"And", "Or", chainFn, "Lt", "Le", "Eq", "Ne", "BoolEq", "PtrEq", "NilNe"}
	lines := map[int]string{}

	for _, fn := range funcs {
		needle := "func " + fn + "("
		if fn == "NilNe" {
			needle = "return p != nil"
		}

		lines[lineOf(t, minimalSrc, needle)] = fn
	}

	check := func(id int, fn, mut string, inner bool, what string) {
		out, _ := runActive(t, plan, bin, dir, id)
		got := outputLines(out)

		for a := range 3 {
			for b := range 3 {
				for c := range 3 {
					if fn != chainFn && c != 0 {
						continue
					}

					want := expect(fn, mut, inner, a, b, c)
					key, val, _ := strings.Cut(want, " => ")

					if got[key] != val {
						t.Errorf("%s: %s = %q, want %q", what, key, got[key], val)
					}
				}
			}
		}
	}

	check(0, "And", "", false, "original")
	check(0, "Or", "", false, "original")
	check(0, chainFn, "", false, "original")

	seen := map[string]int{}

	for _, in := range inputs {
		m := in.Mutant

		fn, ok := lines[m.Line]
		if !ok || !strings.HasSuffix(in.Path, "a.go") || (m.Type != "conditional_binary" && m.Type != "logical_binary") {
			continue
		}

		id, switched := plan.ID[in.Index]
		if !switched {
			t.Errorf("%s: %s -> %s is not switched: %s", fn, m.Original, m.Mutated, plan.Fallback[in.Index])

			continue
		}

		inner := fn == chainFn && isInnerOfChain(inputs, in)

		seen[fn]++

		check(id, fn, m.Mutated, inner, fmt.Sprintf("%s %s -> %s", fn, m.Original, m.Mutated))
	}

	// The result of && on a named boolean type would become a bool; those
	// mutants are left to the overlay engine, which builds them on their own.
	named := lineOf(t, minimalSrc, "func Named(")

	for _, in := range inputs {
		if _, switched := plan.ID[in.Index]; switched && in.Mutant.Line == named && strings.HasSuffix(in.Path, "a.go") {
			t.Errorf("Named: %s -> %s is switched at run time", in.Mutant.Original, in.Mutant.Mutated)
		}
	}

	// The sets of the design: three mutants for a relational operator on
	// ordered operands, two where they are not ordered, four for && and ||.
	for fn, want := range map[string]int{
		"And": 4, "Or": 4, chainFn: 8, "Lt": 3, "Le": 3, "Eq": 3, "Ne": 3, "BoolEq": 2, "PtrEq": 2, "NilNe": 2,
	} {
		if seen[fn] != want {
			t.Errorf("%s: %d mutants switched, want %d", fn, seen[fn], want)
		}
	}
}

// isInnerOfChain reports whether in is the mutant of the inner &&, which
// ends before the outer one does.
func isInnerOfChain(inputs []Input, in Input) bool {
	for _, other := range inputs {
		o := other.Mutant
		if o.Line == in.Mutant.Line && o.Type == in.Mutant.Type && o.EndOffset > in.Mutant.EndOffset {
			return true
		}
	}

	return false
}
