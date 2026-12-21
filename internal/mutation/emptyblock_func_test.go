package mutation

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// emptyBlockLines returns the lines of the empty_block mutants generated for
// src.
func emptyBlockLines(t *testing.T, src string) []int {
	t.Helper()

	path := filepath.Join(t.TempDir(), "input.go")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}

	engine, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatalf("GenerateMutants: %v", err)
	}

	var lines []int

	for _, m := range mutants {
		if m.Type == emptyBlockType {
			lines = append(lines, m.Line)
		}
	}

	slices.Sort(lines)

	return lines
}

// TestGenerateMutants_EmptyBlockSkipsValueFuncBodies verifies that no
// empty_block mutant is generated for the body of a function that returns
// values (it can only fail with "missing return"), while the blocks nested in
// it and the bodies of functions without results are still mutated.
func TestGenerateMutants_EmptyBlockSkipsValueFuncBodies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want []int
	}{
		{
			name: "function with a result",
			src: `package p

func f(n int) int {
	n++
	n--
	return n
}
`,
			want: nil,
		},
		{
			name: "function with named results",
			src: `package p

func f(n int) (m int, err error) {
	n++
	n--
	return n, nil
}
`,
			want: nil,
		},
		{
			name: "method with a result",
			src: `package p

type T struct{ n int }

func (t *T) f() int {
	t.n++
	t.n--
	return t.n
}
`,
			want: nil,
		},
		{
			name: "function without results",
			src: `package p

func f(n *int) {
	*n++
	*n--
}
`,
			want: []int{3},
		},
		{
			name: "block nested in a function with a result",
			src: `package p

func f(n int) int {
	if n > 0 {
		n++
		n--
	}

	return n
}
`,
			want: []int{4},
		},
		{
			name: "literal with a result",
			src: `package p

func f(n *int) {
	g := func() int {
		*n++
		*n--
		return *n
	}

	_ = g
	*n++
}
`,
			want: []int{3},
		},
		{
			name: "literal without results",
			src: `package p

func f(n *int) int {
	g := func() {
		*n++
		*n--
	}

	g()

	return *n
}
`,
			want: []int{4},
		},
		{
			name: "block nested in a literal with a result",
			src: `package p

func f(n int) int {
	g := func() int {
		for i := 0; i < n; i++ {
			n++
			n--
		}

		return n
	}

	return g()
}
`,
			want: []int{5},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := emptyBlockLines(t, tt.src)
			if !slices.Equal(got, tt.want) {
				t.Errorf("empty_block lines = %v, want %v", got, tt.want)
			}
		})
	}
}
