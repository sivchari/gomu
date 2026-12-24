package schemata

import "testing"

// minimalConstSrc has the comparisons and logical operators that are constant
// expressions or case values.
const minimalConstSrc = `package m

var zero, one, two, three = 0, 1, 2, 3

const big = 10

// Values has constant comparisons and logical expressions.
func Values() []bool {
	lt := big < 5
	eq := big == 10
	both := big > 1 && big < 3
	either := big <= 1 || big >= 3

	return []bool{lt, eq, both, either}
}

// Const has a case value that is a constant comparison.
func Const(b bool) int {
	switch b {
	case big < 5:
		return one
	}

	return zero
}

// Tagless has case values that are comparisons.
func Tagless(i int) int {
	switch {
	case i > 3 && i < big:
		return one
	case i == two:
		return three
	}

	return zero
}
`

const minimalConstTest = `package m

import (
	"fmt"
	"testing"
)

func TestAll(t *testing.T) {
	fmt.Println("R:", Values(), Const(true), Const(false))

	for i := -1; i < 12; i++ {
		fmt.Println("R:", i, Tagless(i))
	}
}
`

// TestBuild_MinimalOperatorsInConstantsAndCasesActLikeTheirOwnBuilds runs every
// relational and logical mutant of the minimal set of a constant expression or
// a case value twice, switched on in the one build and built by itself, and
// compares what the tests print.
func TestBuild_MinimalOperatorsInConstantsAndCasesActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	pkg, dir, inputs := loadMinimalPackage(t, map[string]string{"a.go": minimalConstSrc, "a_test.go": minimalConstTest})

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	res := comparePlan(t, minimalConstSrc, dir, inputs, plan, func(in Input) bool {
		return in.Mutant.Type == typeCondBinary || in.Mutant.Type == typeLogicBinary
	})

	for _, tc := range []struct{ needle, original, mutated string }{
		{"lt := big < 5", "<", litFalse},
		{"lt := big < 5", "<", "!="},
		{"eq := big == 10", "==", litFalse},
		{"eq := big == 10", "==", "<="},
		{"both := big > 1", "&&", litLeft},
		{"both := big > 1", "&&", litRight},
		{"both := big > 1", "&&", litFalse},
		{"both := big > 1", "&&", "=="},
		{"either := big <= 1", "||", litTrue},
		{"either := big <= 1", "||", "!="},
		{"case big < 5:", "<", litFalse},
		{"case i > 3 && i < big:", "&&", litFalse},
		{"case i > 3 && i < big:", "<", litFalse},
		{"case i == two:", "==", litFalse},
	} {
		line := lineOf(t, minimalConstSrc, tc.needle)

		reason, found := reasonAt(res.plan, res.inputs, line, tc.original, tc.mutated)
		if !found {
			t.Errorf("%s: no mutant %s -> %s", tc.needle, tc.original, tc.mutated)

			continue
		}

		if reason != "" {
			t.Errorf("%s: %s -> %s is built on its own: %s", tc.needle, tc.original, tc.mutated, reason)
		}
	}
}
