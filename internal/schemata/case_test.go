package schemata

import (
	"slices"
	"strings"
	"testing"
)

// caseSrc has the case values whose mutants are switched in place.
const caseSrc = `package m

// zero and the like keep literals out of the bodies, so that the mutants are the
// case values.
var zero, one, two, three, ten, hundred, thousand, tenk, hundredk = 0, 1, 2, 3, 10, 100, 1000, 10000, 100000

type Name string

type Level int

type Bits uint8

// Kind has case values of a string tag.
func Kind(s string) int {
	switch s {
	case "bool", "boolfunc":
		return one
	case "func":
		return two
	case "":
		return three
	}

	return zero
}

// Named has case values of a named string type.
func Named(n Name) int {
	switch n {
	case "a":
		return one
	case "b", "c":
		return two
	}

	return zero
}

// Any has case values that are compared with an interface.
func Any(v any) int {
	switch v {
	case "a":
		return one
	case 7:
		return two
	case 2.5:
		return three
	}

	return zero
}

// Nums has case values of integer, float and named types.
func Nums(i int, f float64, l Level, b Bits) int {
	n := zero

	switch i {
	case 1, 2:
		n += one
	case 30:
		n += ten
	}

	switch f {
	case 1:
		n += hundred
	case 2.5:
		n += thousand
	}

	switch l {
	case 4:
		n += tenk
	}

	switch b {
	case 254:
		n += hundredk
	}

	return n
}

// Tagless compares case values with true.
func Tagless(i int) int {
	switch {
	case i > 3:
		return one
	case i > 1:
		return two
	}

	return zero
}

// Types has a type switch, whose case values are types.
func Types(v any) int {
	switch v.(type) {
	case int:
		return one
	case [2]string:
		return two
	}

	return zero
}
`

const caseTest = `package m

import (
	"fmt"
	"testing"
)

func out(name string, v ...any) {
	fmt.Println("R:", name, v)
}

func TestAll(t *testing.T) {
	for _, s := range []string{"bool", "boolfunc", "func", "", "x"} {
		out("Kind", s, Kind(s))
	}

	for _, n := range []Name{"a", "b", "c", "d"} {
		out("Named", n, Named(n))
	}

	for _, v := range []any{"a", 7, 2.5, 8, "7"} {
		out("Any", v, Any(v))
	}

	out("Nums", Nums(1, 1, 4, 254), Nums(2, 2.5, 0, 0), Nums(30, 0, 5, 253), Nums(0, 0, 0, 0))
	out("Tagless", Tagless(4), Tagless(2), Tagless(0))
	out("Types", Types(1), Types([2]string{}), Types(""))
}
`

// TestBuild_CaseValuesActLikeTheirOwnBuilds runs every mutant of a case value
// twice, switched on in the one build and built by itself, and compares what
// the tests print.
func TestBuild_CaseValuesActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	vars := lineOf(t, caseSrc, "var zero, one")

	res := compareWithOwnBuilds(t, caseSrc, caseTest, func(in Input) bool {
		return in.Mutant.Line != vars && (in.Mutant.Type == typeStringLit || in.Mutant.Type == typeBoundary)
	})

	for _, tc := range []struct{ needle, original, mutated string }{
		{`case "bool", "boolfunc":`, `"bool"`, `""`},
		{`case "bool", "boolfunc":`, `"boolfunc"`, `""`},
		{`case "":`, `""`, `"mutated"`},
		{`case "b", "c":`, `"c"`, `""`},
		{"case 7:", "7", "8"},
		{"case 1, 2:", "2", "3"},
		{"case 4:", "4", "5"},
		{"case 254:", "254", "253"},
	} {
		line := lineOf(t, caseSrc, tc.needle)

		reason, found := reasonAt(res.plan, res.inputs, line, tc.original, tc.mutated)
		if !found {
			t.Errorf("%s: no mutant %s -> %s", tc.needle, tc.original, tc.mutated)

			continue
		}

		if reason != "" {
			t.Errorf("%s: %s -> %s is built on its own: %s", tc.needle, tc.original, tc.mutated, reason)
		}
	}

	// The case values of a type switch are types: the length of an array type
	// is the only literal there, and it must stay a constant.
	line := lineOf(t, caseSrc, "case [2]string:")

	if reason, found := reasonAt(res.plan, res.inputs, line, "2", "3"); !found || !strings.Contains(reason, "array length") {
		t.Errorf("the length of an array type: reason %q (found %v)", reason, found)
	}

	for _, reasons := range res.reasons {
		for _, r := range slices.Compact(slices.Clone(reasons)) {
			if strings.Contains(r, "a case value") {
				t.Errorf("a case value is left out: %s", r)
			}
		}
	}
}
