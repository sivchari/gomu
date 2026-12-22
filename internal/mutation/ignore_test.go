package mutation

import (
	"slices"
	"strings"
	"testing"
)

func TestIgnore_Directive(t *testing.T) {
	t.Parallel()

	const (
		increment = "++ -> --"
		removal   = "n++ -> <removed>"
		boundary  = "1 -> 2"
		lower     = "1 -> 0"
	)

	tests := []struct {
		name    string
		src     string
		ignored []string
	}{
		{
			name:    "at the end of a line",
			src:     "func f(n int) int {\n\tn++ //gomu:ignore counted elsewhere\n\tn++\n\treturn n\n}",
			ignored: []string{increment, removal},
		},
		{
			name:    "above a line",
			src:     "func f(n int) int {\n\t//gomu:ignore\n\t// More about it.\n\tn++\n\tn++\n\treturn n\n}",
			ignored: []string{increment, removal},
		},
		{
			name:    "in the doc of a function",
			src:     "// f counts.\n//gomu:ignore\nfunc f(n int) int {\n\tn++\n\treturn n\n}\n\nfunc g(n int) int {\n\tn--\n\treturn n\n}",
			ignored: []string{increment, removal},
		},
		{
			name:    "of one mutator",
			src:     "func f() int {\n\treturn g(1) //gomu:ignore:boundary_value the size is arbitrary\n}\n\nfunc g(n int) int { return n }",
			ignored: []string{lower, boundary},
		},
		{
			name: "of another mutator",
			src:  "func f() int {\n\treturn g(1) //gomu:ignore:branch\n}\n\nfunc g(n int) int { return n }",
		},
		{
			name: "of one of the mutators of a mutant",
			src:  "func f(n int) int {\n\tif n > n {\n\t\tn = 0\n\t} else { //gomu:ignore:statement_removal\n\t\tn++\n\t}\n\treturn n\n}",
		},
		{
			name: "of no mutator after a colon",
			src:  "func f(n int) int {\n\tn++ //gomu:ignore:\n\treturn n\n}",
		},
		{
			name: "of another tool",
			src:  "func f(n int) int {\n\tn++ //gomu:ignored\n\treturn n // gomu:ignore\n}",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// The directive holds whether or not every mutant is asked for.
			for _, allMutants := range []bool{false, true} {
				generation := generationOf(t, tt.src, allMutants)

				got := changes(generation.Ignored)
				want := slices.Clone(tt.ignored)
				slices.Sort(want)

				if !slices.Equal(got, want) {
					t.Errorf("all mutants %v: ignored mutants:\n got  %q\n want %q", allMutants, got, want)
				}
			}
		})
	}
}

func TestIgnore_WarnsAboutAnUnknownMutator(t *testing.T) {
	t.Parallel()

	generation := generationOf(t, "func f(n int) int {\n\tn++ //gomu:ignore:boundaries\n\treturn n\n}", false)

	if len(generation.Ignored) != 0 {
		t.Errorf("ignored %q, want nothing", changes(generation.Ignored))
	}

	if len(generation.Warnings) != 1 || !strings.Contains(generation.Warnings[0], `"boundaries"`) {
		t.Errorf("warnings = %q, want one naming boundaries", generation.Warnings)
	}
}
