package schemata

import (
	"strings"
	"testing"
)

// postSrc has for loops whose post statements are mutated. The loops stop by
// themselves after 20 steps, so that no mutant of the loop runs forever.
const postSrc = `package m

import "fmt"

// Count has a post statement that is an increment.
func Count(n int) (sum, steps int) {
	for i := 0; i < n; i++ {
		sum += i
		steps++

		if steps > 20 {
			break
		}
	}

	return sum, steps
}

// Two has a post statement that assigns two variables.
func Two(n int) (sum, steps int) {
	for i, j := 0, n; i < j; i, j = i+1, j-1 {
		sum += i * j
		steps++

		if steps > 20 {
			break
		}
	}

	return sum, steps
}

// Step has a post statement that is a compound assignment.
func Step(n int) (sum, steps int) {
	for i := 0; i < n; i += 2 {
		sum += i
		steps++

		if steps > 20 {
			break
		}
	}

	return sum, steps
}

func bump(p *int) { *p++ }

// Call has a post statement that is a call.
func Call(n int) (sum, steps int) {
	for i := 0; i < n; bump(&i) {
		sum += i
		steps++

		if steps > 20 {
			break
		}
	}

	return sum, steps
}

// Funcs keeps the variable of each iteration in a closure.
func Funcs() string {
	var fs []func() int

	for i := 0; i < 3; i++ {
		fs = append(fs, func() int { return i })

		if len(fs) > 20 {
			break
		}
	}

	var got []int

	for _, f := range fs {
		got = append(got, f())
	}

	return fmt.Sprint(got)
}

// Down counts a result variable, which the post statement changes.
func Down(n int) (k int) {
	steps := 0

	for k = n; k > 0; k-- {
		steps++

		if steps > 20 {
			break
		}
	}

	return k + steps
}

// Init has a statement in the init of a loop, which stays as it is.
func Init(n int) (k int) {
	steps := 0

	for k = n - 1; k < n; k++ {
		steps++

		if steps > 20 {
			break
		}
	}

	return k + steps
}
`

const postTest = `package m

import (
	"fmt"
	"testing"
)

func out(name string, v ...interface{}) {
	fmt.Println("R:", name, v)
}

func TestAll(t *testing.T) {
	out("Count", fmt.Sprint(Count(4)), fmt.Sprint(Count(0)))
	out("Two", fmt.Sprint(Two(5)))
	out("Step", fmt.Sprint(Step(7)))
	out("Call", fmt.Sprint(Call(3)))
	out("Funcs", Funcs())
	out("Down", Down(3))
	out("Init", Init(3))
}
`

// statementTypes are the mutant types of simple statements.
var statementTypes = map[string]bool{
	typeArithIncDec: true, typeArithAssign: true, typeSelfAssign: true,
	typeStmtRemoval: true, typeAssignRemoval: true, typeExprRemoval: true,
}

// TestBuild_PostStatementsActLikeTheirOwnBuilds runs every mutant of the post
// statement of a for loop twice, switched on in the one build and built by
// itself, and compares what the tests print. The loop variables of a module
// of Go 1.22 are those of the iteration, those of an older one are shared by
// all of them, and the post statement must see the same ones either way.
func TestBuild_PostStatementsActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	comparePostStatements(t, testGoMod, "R: Funcs [[0 1 2]]")
}

// TestBuild_PostStatementsOfAnOldModuleActLikeTheirOwnBuilds is
// TestBuild_PostStatementsActLikeTheirOwnBuilds for a module older than Go
// 1.22.
func TestBuild_PostStatementsOfAnOldModuleActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	comparePostStatements(t, "module example.com/m\n\ngo 1.12\n", "R: Funcs [[3 3 3]]")
}

// comparePostStatements compares the post statements of the module with goMod,
// whose Funcs must print funcs.
func comparePostStatements(t *testing.T, goMod, funcs string) {
	t.Helper()

	res := compareWithOwnBuildsIn(t, goMod, postSrc, postTest, func(in Input) bool { return statementTypes[in.Mutant.Type] })

	if !strings.Contains(res.original, funcs) {
		t.Errorf("the loop variables of the iterations are not as the module's version has them:\n%s", res.original)
	}

	checkPostSites(t, res)
}

func checkPostSites(t *testing.T, res ownBuildResult) {
	t.Helper()

	for _, tc := range []struct{ needle, original, mutated string }{
		{"for i := 0; i < n; i++ {", "++", "--"},
		{"for i := 0; i < n; i++ {", "i++", "<removed>"},
		{"for i, j := 0, n; i < j; i, j = i+1, j-1 {", "+", "-"},
		{"for i := 0; i < n; i += 2 {", "+=", "-="},
		{"for i := 0; i < n; i += 2 {", "+=", "="},
		{"for i := 0; i < n; bump(&i) {", "bump(&i)", "<removed>"},
	} {
		line := lineOf(t, postSrc, tc.needle)

		var found bool

		for _, in := range res.inputs {
			m := in.Mutant
			if m.Line != line || m.Original != tc.original {
				continue
			}

			if m.Mutated != tc.mutated {
				continue
			}

			found = true

			if _, ok := res.plan.ID[in.Index]; !ok {
				t.Errorf("%s: %s -> %s is built on its own: %s", tc.needle, m.Original, m.Mutated, res.plan.Fallback[in.Index])
			}
		}

		if !found {
			t.Errorf("%s: no mutant %s -> %s", tc.needle, tc.original, tc.mutated)
		}
	}

	// The init statement of a loop stays as it is: it may declare the variables
	// of the loop, and a function literal would hide them.
	line := lineOf(t, postSrc, "for k = n - 1; k < n; k++ {")

	if reason, found := reasonAt(res.plan, res.inputs, line, "k", "<removed>"); !found || !strings.Contains(reason, "not a statement of a block") {
		t.Errorf("the init statement of a loop: reason %q (found %v)", reason, found)
	}
}
