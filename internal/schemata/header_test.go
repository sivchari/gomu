package schemata

import (
	"strings"
	"testing"
)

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
	typeArithIncDec: true, typeArithAssign: true, typeSelfAssign: true,
	typeStmtRemoval: true, typeAssignRemoval: true, typeExprRemoval: true,
	typeEmptyBlock: true, typeBranchCond: true, typeLoopCond: true,
}

// TestBuild_HeaderStatementsActLikeTheirOwnBuilds runs every mutant of a
// statement in the header of an if, a for or a switch switched on in the one
// build, and compares what the tests print, the lines of panics and of calls
// included, with what was recorded for the mutant built by itself.
func TestBuild_HeaderStatementsActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	checkHeaderSites(t, compareWithOwnBuilds(t, headerStatements))
}

// TestBuild_HeaderStatementsOfAnOldModuleActLikeTheirOwnBuilds is
// TestBuild_HeaderStatementsActLikeTheirOwnBuilds for a module older than Go
// 1.22, where a line directive in front of a loop can change what it does.
func TestBuild_HeaderStatementsOfAnOldModuleActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	compareWithOwnBuilds(t, headerStatementsOfAnOldModule)
}

func checkHeaderSites(t *testing.T, res ownBuildResult) {
	t.Helper()

	for _, tc := range []struct{ needle, original, mutated string }{
		{"if x = n + 1; x > 2 {", "x", "<removed>"},
		{`if a = note("first"); n == 0 {`, "a", "<removed>"},
		{`else if b += note("second"); n == 1 {`, "b", "<removed>"},
		{`else if b += note("second"); n == 1 {`, "+=", "-="},
		{`else if note("third"); n == 2 {`, `note("third")`, "<removed>"},
		{"for i = 1; i < n; i++ {", "i", "<removed>"},
		{"for k += 2; k < n; k++ {", "k", "<removed>"},
		{"for k += 2; k < n; k++ {", "+=", "="},
		{"if c <- 1; len(c) > 0 {", "c <- 1", "<removed>"},
		{"for k++; steps < n; {", "k++", "<removed>"},
		{"for k++; steps < n; {", "++", "--"},
		{"for m = 1; m < n; m++ {", "m", "<removed>"},
		{"for x = 2; ; x++ {", "x", "<removed>"},
		{"if x = n; x > 0 {", "x", "<removed>"},
		{"switch x = n * 2; x {", "x", "<removed>"},
		{"switch x += 1; {", "+=", "-="},
		{"switch x += 1; x +", "x", "<removed>"},
		{"switch v = x; v.(type) {", "v", "<removed>"},
		{"switch x = n + 1; x {", "x", "<removed>"},
		{"\t\tif x = n; x > 0 {", "x", "<removed>"},
		{"if x += func() (y int) {", "x", "<removed>"},
		{"for y = 3; y > n; y-- {", "y", "<removed>"},
		{"for k = 1", "k", "<removed>"},
		{"switch x = k", "x", "<removed>"},
		{"if x = sum(n,", "x", "<removed>"},
		{"for x = sum(n,", "x", "<removed>"},
		{"x = sum(n, 3); x > 0 {", "x", "<removed>"},
		{"if x = xs[i]; x > 0 {", "x", "<removed>"},
		{"for x = xs[i+1]; x < 0; x = 0 {", "x", "<removed>"},
		{"switch x = xs[i+2]; x {", "x", "<removed>"},
	} {
		line := lineOf(t, headerSrc, tc.needle)

		reason, found := reasonAt(res.plan, res.inputs, line, tc.original, tc.mutated)

		switch {
		case !found:
			t.Errorf("%q: no mutant %s -> %s at line %d", tc.needle, tc.original, tc.mutated, line)
		case reason != "":
			t.Errorf("%q: %s -> %s is built on its own: %s", tc.needle, tc.original, tc.mutated, reason)
		}
	}

	// A goto to the loop runs its init again, which it would not find with the
	// init in front of the loop.
	for needle, want := range map[string]string{
		"for k = 0; k < n; k++ {":    "a goto jumps to the statement",
		"if r = recover(); r != nil": "the code calls recover",
	} {
		original := "k"
		if strings.Contains(needle, "recover") {
			original = "r"
		}

		reason, found := reasonAt(res.plan, res.inputs, lineOf(t, headerSrc, needle), original, "<removed>")
		if !found || reason != want {
			t.Errorf("%q: reason %q (found %v), want %q", needle, reason, found, want)
		}
	}
}
