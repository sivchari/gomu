package schemata

import (
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/schemata/testdata/ownbuild"
)

// TestBuild_HeaderStatementsActLikeTheirOwnBuilds runs every mutant of a
// statement in the header of an if, a for or a switch switched on in the one
// build, and compares what the tests print, the lines of panics and of calls
// included, with what was recorded for the mutant built by itself.
func TestBuild_HeaderStatementsActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	checkHeaderSites(t, compareWithOwnBuilds(t, ownbuild.HeaderStatements))
}

// TestBuild_HeaderStatementsOfAnOldModuleActLikeTheirOwnBuilds is
// TestBuild_HeaderStatementsActLikeTheirOwnBuilds for a module older than Go
// 1.22, where a line directive in front of a loop can change what it does.
func TestBuild_HeaderStatementsOfAnOldModuleActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	compareWithOwnBuilds(t, ownbuild.LegacyHeaderStatements)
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
		line := lineOf(t, ownbuild.HeaderStatements.Source, tc.needle)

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

		reason, found := reasonAt(res.plan, res.inputs, lineOf(t, ownbuild.HeaderStatements.Source, needle), original, "<removed>")
		if !found || reason != want {
			t.Errorf("%q: reason %q (found %v), want %q", needle, reason, found, want)
		}
	}
}
