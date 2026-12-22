package gomu

import (
	"strings"
	"testing"
)

func TestWriteSurvivorsText_JoinsChangesAtTheSamePlace(t *testing.T) {
	survivor := func(id, mutated string) Survivor {
		return Survivor{
			ID: id, Status: "SURVIVED", File: "a.go", Line: 3, Column: 14, Function: "F",
			Mutator: "boundary", Original: "10", Mutated: mutated,
			Change:  "the constant `10` became `" + mutated + "`.",
			Missing: "no test depends on the exact value `10` here.",
			Command: "gomu run --only " + id,
			snippet: &snippet{first: 3, before: []string{"\treturn x < 10"}, after: []string{"\treturn x < " + mutated}},
		}
	}

	var b strings.Builder

	if err := writeSurvivorsText(&b, []Survivor{survivor("aaa", "11"), survivor("bbb", "9")}); err != nil {
		t.Fatal(err)
	}

	want := "aaa, bbb  a.go:3  F  boundary\n" +
		"  - 3 | \treturn x < 10\n" +
		"  + 3 | \treturn x < 11\n" +
		"  + 3 | \treturn x < 9\n" +
		"  Change: the constant `10` became `11`.\n" +
		"  Change: the constant `10` became `9`.\n" +
		"  Missing: no test depends on the exact value `10` here.\n" +
		"  Check: gomu run --only aaa,bbb\n"

	if !strings.HasSuffix(b.String(), "\n\n"+want) {
		t.Errorf("output:\n%s\nwant the block:\n%s", b.String(), want)
	}

	if !strings.Contains(b.String(), "2 mutants survived") {
		t.Errorf("the header does not count the mutants:\n%s", b.String())
	}
}
