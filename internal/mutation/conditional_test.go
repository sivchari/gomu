package mutation

import (
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// TestConditionalMutator_Mutate_Candidates covers operators and constants before type checking.
func TestConditionalMutator_Mutate_Candidates(t *testing.T) {
	t.Parallel()

	tests := map[string][]string{
		"a < b":  {"<=", ">", ">=", "==", "!=", "false"},
		"a <= b": {"<", ">", ">=", "==", "!=", "true"},
		"a > b":  {">=", "<", "<=", "==", "!=", "false"},
		"a >= b": {">", "<", "<=", "==", "!=", "true"},
		"a == b": {"!=", "<", "<=", ">", ">=", "false", "true"},
		"a != b": {"==", "<", "<=", ">", ">=", "true", "false"},
	}

	for src, want := range tests {
		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatalf("failed to parse expression: %v", err)
		}

		var got []string
		for _, m := range (&ConditionalMutator{}).Mutate(expr, token.NewFileSet()) {
			got = append(got, m.Mutated)
		}

		if !slices.Equal(got, want) {
			t.Errorf("Mutate(%s) = %q, want %q", src, got, want)
		}
	}
}
