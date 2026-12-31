package ownbuild

// headerSrc has a statement with mutants in the header of each statement that
// can have one. Every loop gives up after 20 steps or so, so that no mutant of
// it runs forever.
const headerSrc = `package m

import "runtime"

// Caller returns the name and the line of the function that calls it.
func Caller() (string, int) {
	pc, _, line, _ := runtime.Caller(1)

	return runtime.FuncForPC(pc).Name(), line
}

// If has an assignment in the header of an if.
func If(n int) int {
	x := 0

	if x = n + 1; x > 2 {
		return x
	}

	return -x
}

// Chain has a statement in the header of each if of a chain, which runs only
// when the conditions before it are false.
func Chain(n int) (trace []string, a, b int) {
	note := func(s string) int {
		trace = append(trace, s)

		return len(trace)
	}

	if a = note("first"); n == 0 {
		return trace, a, b
	} else if b += note("second"); n == 1 {
		return trace, a, b
	} else if note("third"); n == 2 {
		return trace, a, b
	} else {
		return trace, a + 10, b + 10
	}
}

// ForInit has a statement in the init of a loop, whose closures share the
// variable it assigns.
func ForInit(n int) (got []int, i int) {
	var fs []func() int

	steps := 0

	for i = 1; i < n; i++ {
		fs = append(fs, func() int { return i })
		steps++

		if steps > 20 {
			break
		}
	}

	for _, f := range fs {
		got = append(got, f())
	}

	return got, i
}

// Inits has each other kind of statement in the header of a loop or an if.
func Inits(n int) (k, sent, steps int) {
	c := make(chan int, 4)

	for k += 2; k < n; k++ {
		steps++

		if steps > 20 {
			break
		}
	}

	if c <- 1; len(c) > 0 {
		sent = len(c)
	}

	for k++; steps < n; {
		steps++

		if steps > 20 {
			break
		}
	}

	return k, sent, steps
}

// Labeled has a labeled loop that its body breaks out of and continues.
func Labeled(n int) (sum, m, j int) {
	steps := 0

outer:
	for m = 1; m < n; m++ {
		for j = 0; j < n; j++ {
			steps++

			if steps > 40 {
				break outer
			}

			if j > m {
				continue outer
			}

			sum += j
		}
	}

	return sum, m, j
}

// Forever ends in a loop without a condition, which only its init bounds.
func Forever(n int) int {
	var x int

	steps := 0

	for x = 2; ; x++ {
		steps++

		if x >= n || steps > 20 {
			return x
		}
	}
}

// Last ends in an if with both branches returning.
func Last(n int) int {
	var x int

	if x = n; x > 0 {
		return x
	} else {
		return -x
	}
}

// Switches has a statement in the header of switches, one of them on two lines.
func Switches(n int) (x, hits int) {
	switch x = n * 2; x {
	case 4:
		hits += 1
	default:
		hits += 2
	}

	switch x += 1; {
	case x > 4:
		hits += 10
	}

	switch x += 1; x +
		0 {
	case 6:
		hits += 100
	}

	var v interface{}

	switch v = x; v.(type) {
	case int:
		hits += 1000
	}

	return x, hits
}

// Broken has a labeled switch that a loop in it breaks out of.
func Broken(n int) (x, got int) {
sw:
	switch x = n + 1; x {
	case 2:
		for {
			got = 7

			break sw
		}
	}

	return x, got
}

// Nested has a statement with a header statement inside another one.
func Nested(n int) (total, x int) {
	total = 1
	total += func() int {
		if x = n; x > 0 {
			return x
		}

		return 5
	}()

	if x += func() (y int) {
		for y = 3; y > n; y-- {
			if y < -20 {
				break
			}
		}

		return y
	}(); x > 100 {
		total = 100
	}

	return total, x
}

// Who has a statement in a header that asks who calls.
func Who() (name string, line int) {
	if name, line = Caller(); name != "" {
		return name, line
	}

	return "none", line
}

// Lines has header statements on lines of their own, with a call below each
// that tells which line it is on.
func Lines(n int) (at [4]int) {
	var x int

	if x = sum(n,
		1); x > 0 {
		_, at[0] = Caller()
	}

	for x = sum(n,
		2); x > 0; x = 0 {
		_, at[1] = Caller()
	}

	if
	x = sum(n, 3); x > 0 {
		_, at[2] = Caller()
	}

	_, at[3] = Caller()

	return at
}

func sum(a, b int) int { return a + b }

// At panics in a statement in a header when i is out of range.
func At(xs []int, i int) (x int) {
	if x = xs[i]; x > 0 {
		return x
	}

	for x = xs[i+1]; x < 0; x = 0 {
		return x
	}

	switch x = xs[i+2]; x {
	}

	return x
}

// Deferred recovers in the header of an if.
func Deferred(x int) (r interface{}) {
	defer func() {
		if r = recover(); r != nil {
			return
		}
	}()

	if x > 0 {
		panic(x)
	}

	return nil
}

// Unwritten has headers whose semicolons are the ones the ends of the lines
// stand for.
func Unwritten(n int) (k, x int) {
	for k = 1
	k < n
	k++ {
		if k > 20 {
			break
		}
	}

	switch x = k
	x {
	case 3:
		x += 100
	}

	return k, x
}

// Jump goes back to a labeled loop, which runs its init again.
func Jump(n int) (k, tries int) {
	steps := 0

again:
	for k = 0; k < n; k++ {
		steps++

		if steps > 20 {
			break
		}

		if tries < 1 && k == 1 {
			tries++
			goto again
		}
	}

	return k, tries
}
`

const headerTest = `package m

import (
	"fmt"
	"regexp"
	"runtime/debug"
	"testing"
)

func out(name string, v ...interface{}) {
	fmt.Println("R:", name, fmt.Sprint(v...))
}

// panicked returns what f panics with, and the lines of a.go on its stack.
func panicked(f func()) (s string) {
	defer func() {
		if r := recover(); r != nil {
			lines := regexp.MustCompile("a[.]go:[0-9]+").FindAllString(string(debug.Stack()), -1)
			s = fmt.Sprint(r, lines)
		}
	}()

	f()

	return "none"
}

func TestAll(t *testing.T) {
	for n := 0; n < 4; n++ {
		out("If", If(n))
		out("Chain", fmt.Sprint(Chain(n)))
		out("Last", Last(n-1))
		out("Broken", fmt.Sprint(Broken(n)))
		out("Switches", fmt.Sprint(Switches(n)))
		out("Nested", fmt.Sprint(Nested(n)))
		out("Jump", fmt.Sprint(Jump(n)))
	}

	out("ForInit", fmt.Sprint(ForInit(4)))
	out("Inits", fmt.Sprint(Inits(5)))
	out("Labeled", fmt.Sprint(Labeled(4)))
	out("Forever", Forever(5))
	out("Unwritten", fmt.Sprint(Unwritten(3)))
	out("Who", fmt.Sprint(Who()))
	out("Lines", Lines(1))

	for i := 0; i < 4; i++ {
		out("At", panicked(func() { At([]int{1, 2, 3}, i) }))
	}

	out("Deferred", Deferred(1), Deferred(0))
}
`

// headerTypes are the mutant types compared on headerSrc: those of simple
// statements, and those whose sites hold them.
var headerTypes = map[string]bool{
	"arithmetic_incdec": true, "arithmetic_assign": true, "remove_self_assignments": true,
	"statement_removal": true, "assignment_removal": true, "expression_removal": true,
	"empty_block": true, "branch_condition": true, "loop_condition": true,
}

// HeaderStatements exercises statements in the headers of control structures.
var HeaderStatements = Fixture{
	Name: "header_statements", Source: headerSrc, TestSource: headerTest, Types: headerTypes,
}

// LegacyHeaderStatements exercises the same headers under pre-Go 1.22 semantics.
var LegacyHeaderStatements = Fixture{
	Name: HeaderStatements.Name, GoMod: "module example.com/m\n\ngo 1.12\n",
	Source: headerSrc, TestSource: headerTest, Types: headerTypes,
	WithoutLineDirectives: "header_statements_without_line_directives.txt",
}
