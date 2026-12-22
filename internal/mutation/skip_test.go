package mutation

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// generationOf writes src, a file of package p without its package clause, and
// returns what the engine generates for it.
func generationOf(t *testing.T, src string, allMutants bool) Generation {
	t.Helper()

	path := filepath.Join(t.TempDir(), "input.go")
	if err := os.WriteFile(path, []byte("package p\n\n"+src+"\n"), 0o600); err != nil {
		t.Fatalf("failed to write input: %v", err)
	}

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}

	engine.SetAllMutants(allMutants)

	generation, err := engine.Generate(path)
	if err != nil {
		t.Fatalf("failed to generate mutants: %v", err)
	}

	return generation
}

// changes returns "original -> mutated" of each mutant, followed by the rule
// that left it out, sorted.
func changes(mutants []Mutant) []string {
	out := make([]string, 0, len(mutants))

	for _, m := range mutants {
		change := m.Original + " -> " + m.Mutated
		if rule := m.SkippedBy(); rule != "" {
			change += ": " + rule
		}

		out = append(out, change)
	}

	slices.Sort(out)

	return out
}

type skipCase struct {
	name string
	src  string
	// skipped is every mutant of src that is left out, so that a case with
	// none is a near miss: all of its mutants must be generated.
	skipped []string
}

func runSkipCases(t *testing.T, cases []skipCase) {
	t.Helper()

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			generation := generationOf(t, tt.src, false)

			want := slices.Clone(tt.skipped)
			slices.Sort(want)

			if got := changes(generation.Skipped); !slices.Equal(got, want) {
				t.Errorf("skipped mutants:\n got  %q\n want %q", got, want)
			}

			if len(generation.Mutants) == 0 {
				t.Error("no mutant is generated, so the case checks nothing")
			}

			if all := generationOf(t, tt.src, true); len(all.Skipped) != 0 {
				t.Errorf("with every mutant, %q are still skipped", changes(all.Skipped))
			}
		})
	}
}

func TestSkip_ComparisonsWithAConstant(t *testing.T) {
	t.Parallel()

	runSkipCases(t, []skipCase{
		{
			name: "len equal to zero",
			src:  `func f(x []int) bool { return len(x) == 0 }`,
			skipped: []string{
				"== -> <=: equivalent_comparison",
			},
		},
		{name: "len equal to one", src: `func f(x []int) bool { return len(x) == 1 }`},
		{name: "len above zero", src: `func f(x []int) bool { return len(x) > 0 }`, skipped: []string{"> -> !=: equivalent_comparison"}},
		{name: "int above zero", src: `func f(x int) bool { return x > 0 }`},
		{
			name:    "len below zero",
			src:     `func f(x []int) bool { return len(x) < 0 }`,
			skipped: []string{"0 -> 1: repeated_comparison", "< -> false: equivalent_comparison"},
		},
		{
			name: "unsigned below one",
			src:  `func f(x uint) bool { return x < 1 }`,
			skipped: []string{
				"1 -> 0: repeated_comparison",
				"1 -> 2: repeated_comparison",
			},
		},
		{name: "literal moved across the boundary", src: `func f(x int) bool { return x < 10 }`, skipped: []string{"10 -> 11: repeated_comparison"}},
		{name: "literal on the left", src: `func f(x int) bool { return 10 > x }`, skipped: []string{"10 -> 11: repeated_comparison"}},
		{name: "float is not an integer", src: `func f(x float64) bool { return x < 10 }`},
		{
			name: "string above the empty one",
			src:  `func f(s string) bool { return s != "" }`,
			skipped: []string{
				"!= -> >: equivalent_comparison",
			},
		},
		{name: "string other than a", src: `func f(s string) bool { return s != "a" }`},
		{
			name:    "range index is not negative",
			src:     `func f(x []int) (n int) { for i := range x { n += b(i > 0) }; return n }; func b(bool) int { return 1 }`,
			skipped: []string{"> -> !=: equivalent_comparison"},
		},
		{
			name: "range index that is written",
			src:  `func f(x []int) (n int) { for i := range x { i--; n += b(i > 0) }; return n }; func b(bool) int { return 1 }`,
		},
		{
			name: "masked byte at its greatest",
			src:  `func f(x byte) bool { return x&0xe0 == 0xe0 }`,
			skipped: []string{
				"0xe0 -> 0xe1: repeated_comparison",
				"== -> >=: equivalent_comparison",
			},
		},
		{name: "masked byte below its greatest", src: `func f(x byte) bool { return x&0xe0 == 0x20 }`},
	})
}

func TestSkip_FalseConditionOfAnIfWithoutElse(t *testing.T) {
	t.Parallel()

	runSkipCases(t, []skipCase{
		{name: "emptied body stands for false", src: `func f(ok bool, n int) int { if ok { n++ }; return n }`, skipped: []string{"ok -> false: false_if_condition"}},
		{name: "with else", src: `func f(ok bool, n int) int { if ok { n++ } else { n-- }; return n }`},
		{name: "condition that calls", src: `func f(n int) int { if g() { n++ }; return n }; func g() bool { return b }; var b bool`},
		{name: "body that alone reads a variable", src: `func f(ok bool, n int) int { m := n; if ok { n = m }; return n }`},
		{
			name:    "body that alone reads a parameter",
			src:     `func f(ok bool, m int) (n int) { if ok { n = m }; return n }`,
			skipped: []string{"ok -> false: false_if_condition"},
		},
		{
			name: "comparison that never holds",
			src:  `func f(s string, n int) int { if s != "" { n++ }; return n }`,
			skipped: []string{
				"!= -> <: false_if_condition",
				"!= -> >: equivalent_comparison",
				`s != "" -> false: repeated_comparison`,
			},
		},
	})
}

func TestSkip_Values(t *testing.T) {
	t.Parallel()

	runSkipCases(t, []skipCase{
		{name: "return of zero in hexadecimal", src: `func f() int { return 0x0 }`, skipped: []string{"0x0 -> 0: same_value"}},
		{name: "return of zero as a float", src: `func f(x int) (float64, int) { return 0.0, x + 2 }`, skipped: []string{"0.0 -> 0: same_value"}},
		{name: "return of one", src: `func f() int { return 0x1 }`},
		{name: "or of separate bytes", src: `func f(a, b byte) int { return int(a)<<8 | int(b) }`, skipped: []string{"| -> ^: disjoint_bits"}},
		{name: "or of overlapping bytes", src: `func f(a, b byte) int { return int(a)<<4 | int(b) }`},
		{name: "or of a signed low part", src: `func f(a byte, b int8) int { return int(a)<<8 | int(b) }`},
		{name: "or of a mask and a bit outside it", src: `func f(x byte) byte { return x&0x0f | 0x40 }`, skipped: []string{"| -> ^: disjoint_bits"}},
		{name: "or of a mask and a bit inside it", src: `func f(x byte) byte { return x&0x4f | 0x40 }`},
		{name: "plus one", src: `func f(x int) int { return x + 1 }`, skipped: []string{"+ -> /: identity_operand"}},
		{name: "plus two", src: `func f(x int) int { return x + 2 }`},
		{name: "times one", src: `func f(x int) int { return x * 1 }`, skipped: []string{"* -> /: identity_operand"}},
		{name: "minus zero", src: `func f(x int) int { return x - 0 }`, skipped: []string{"- -> +: identity_operand"}},
		{name: "minus zero of a float", src: `func f(x float64) float64 { return x - 0 }`},
	})
}

func TestSkip_ExclusiveOperands(t *testing.T) {
	t.Parallel()

	runSkipCases(t, []skipCase{
		{name: "two values of one byte", src: `func f(c byte) bool { return c == 'a' || c == 'b' }`, skipped: []string{"|| -> !=: exclusive_operands"}},
		{name: "values of two bytes", src: `func f(c, d byte) bool { return c == 'a' || d == 'b' }`},
		{name: "outside a range", src: `func f(c byte) bool { return c < '0' || c > '9' }`, skipped: []string{"|| -> !=: exclusive_operands"}},
		{name: "overlapping ranges", src: `func f(c byte) bool { return c > '0' || c < '9' }`},
		{name: "neither of two strings", src: `func f(s string) bool { return s != "a" && s != "b" }`, skipped: []string{"&& -> ==: exclusive_operands"}},
		{name: "same string twice", src: `func f(s string) bool { return s != "a" && s != "a" }`},
	})
}

func TestSkip_CountingLoop(t *testing.T) {
	t.Parallel()

	runSkipCases(t, []skipCase{
		{
			name:    "over a slice",
			src:     `func f(x []int) (n int) { for i := 0; i < len(x); i++ { n += x[i] }; return n }`,
			skipped: []string{"< -> !=: counting_loop"},
		},
		{name: "counter written in the body", src: `func f(x []int) (n int) { for i := 0; i < len(x); i++ { i++ }; return n }`},
		{name: "slice grown in the body", src: `func f(x []int) (n int) { for i := 0; i < len(x); i++ { x = x[1:] }; return n }`},
		{name: "by two over a slice", src: `func f(x []int) (n int) { for i := 0; i < len(x); i += 2 { n++ }; return n }`},
		{name: "bound in a variable", src: `func f(m int) (n int) { for i := 0; i < m; i++ { n++ }; return n }`},
		{
			name:    "by two to an even constant",
			src:     `func f() (n int) { for i := 0; i < 32; i += 2 { n++ }; return n }`,
			skipped: []string{"< -> !=: counting_loop", "32 -> 33: repeated_comparison"},
		},
		{
			name:    "by two past an odd constant",
			src:     `func f() (n int) { for i := 0; i < 33; i += 2 { n++ }; return n }`,
			skipped: []string{"33 -> 34: repeated_comparison"},
		},
	})
}

func TestSkip_WhatIsNeverRead(t *testing.T) {
	t.Parallel()

	const binary = "import \"encoding/binary\"\n\n"

	runSkipCases(t, []skipCase{
		{
			name: "probe of an array",
			src:  `func f(a [4]byte) byte { _ = a[3]; return a[0] }`,
			skipped: []string{
				"3 -> 2: unobserved",
				"3 -> 4: unobserved",
				"_ -> <removed>: unobserved",
			},
		},
		{name: "probe of a slice", src: `func f(a []byte) byte { _ = a[3]; return a[0] }`},
		{
			name:    "end of an array read from the start",
			src:     binary + `func f(a [8]byte) uint16 { return binary.BigEndian.Uint16(a[0:2]) }`,
			skipped: []string{"2 -> 3: unobserved"},
		},
		{name: "end of a slice", src: binary + `func f(a []byte) uint16 { return binary.BigEndian.Uint16(a[0:2]) }`},
	})
}

func TestSkip_ArgumentsThatMeanTheSame(t *testing.T) {
	t.Parallel()

	const strconv = "import \"strconv\"\n\n"

	runSkipCases(t, []skipCase{
		{
			name:    "bit size of ParseFloat",
			src:     strconv + `func f(s string, n int) (float64, int, error) { v, err := strconv.ParseFloat(s, 64); return v, n + 2, err }`,
			skipped: []string{"64 -> 63: same_argument", "64 -> 65: same_argument"},
		},
		{name: "bit size 32 of ParseFloat", src: strconv + `func f(s string) (float64, error) { return strconv.ParseFloat(s, 32) }`},
		{name: "bit size of ParseInt", src: strconv + `func f(s string) (int64, error) { return strconv.ParseInt(s, 0, 64) }`},
		{
			name:    "negative precision of FormatFloat",
			src:     strconv + `func f(x float64) string { return strconv.FormatFloat(x, 'g', -1, 64) }`,
			skipped: []string{"1 -> 2: same_argument"},
		},
		{
			name: "own function named like it",
			src:  `func f(s string) float64 { return ParseFloat(s, 64) }; func ParseFloat(string, int) float64 { return 0 }`,
		},
	})
}

func TestSkip_RepeatedTableValue(t *testing.T) {
	t.Parallel()

	runSkipCases(t, []skipCase{
		{
			name: "four times",
			src:  `var t = []byte{9, 9, 9, 9}`,
			skipped: []string{
				"9 -> 10: repeated_table_value", "9 -> 10: repeated_table_value", "9 -> 10: repeated_table_value",
				"9 -> 8: repeated_table_value", "9 -> 8: repeated_table_value", "9 -> 8: repeated_table_value",
			},
		},
		{name: "three times", src: `var t = []byte{9, 9, 9}`},
		{name: "values of a map", src: `var t = map[int]int{1: 9, 2: 9, 3: 9, 4: 9}`},
	})
}

func TestSkip_KeepsTheIDsOfTheOthers(t *testing.T) {
	t.Parallel()

	const src = `func f() (int, []int) { t := []int{9, 9, 9, 9}; return 9, t }`

	some, all := generationOf(t, src, false), generationOf(t, src, true)

	ids := make(map[int]string)

	for _, m := range all.Mutants {
		if m.Mutated == "10" {
			ids[m.StartOffset] = m.ID
		}
	}

	checked := 0

	for _, m := range some.Mutants {
		if m.Mutated == "10" {
			checked++

			if ids[m.StartOffset] != m.ID {
				t.Errorf("mutant at offset %d is %s, want %s as with every mutant", m.StartOffset, m.ID, ids[m.StartOffset])
			}
		}
	}

	if checked != 2 || len(some.Skipped) == 0 {
		t.Fatalf("checked %d mutants with %d left out, want 2 with some left out", checked, len(some.Skipped))
	}
}
