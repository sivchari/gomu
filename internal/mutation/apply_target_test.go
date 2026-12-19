package mutation

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// generateFromSource writes src to a temporary file and returns the mutants
// GenerateMutants produces for it.
func generateFromSource(t *testing.T, src string) []Mutant {
	t.Helper()

	path := filepath.Join(t.TempDir(), "input.go")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("failed to write input: %v", err)
	}

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatalf("failed to generate mutants: %v", err)
	}

	return mutants
}

// appliedReturns applies every mutant of the given type to src and returns the
// first return statement of each result, one per mutant, in mutant order.
func appliedReturns(t *testing.T, src string, mutants []Mutant, mutatorType string) []string {
	t.Helper()

	out := make([]string, 0, len(mutants))

	for _, m := range mutants {
		if m.Type != mutatorType {
			continue
		}

		got, err := ApplyMutantToSource([]byte(src), "input.go", m)
		if err != nil {
			t.Fatalf("ApplyMutantToSource(%+v): %v", m, err)
		}

		_, after, _ := strings.Cut(string(got), "return ")
		line, _, _ := strings.Cut(after, "\n")
		out = append(out, "return "+line)
	}

	return out
}

// TestApplyMutantToSource_NestedBinaryExpr checks that the inner and the outer
// BinaryExpr of a left-associative chain, which begin at the same Line:Column,
// each get their own mutant applied to their own node.
func TestApplyMutantToSource_NestedBinaryExpr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		src         string
		mutantType  string
		wantMutated string
		want        []string
	}{
		{
			name:        "logical and chain",
			src:         "package p\n\nfunc f(a, b, c bool) bool {\n\treturn a && b && c\n}\n",
			mutantType:  logicalBinaryType,
			wantMutated: "==",
			// Mutants are produced outer node first: (a && b) == c, then a == b inside.
			want: []string{"return (a && b) == c", "return a == b && c"},
		},
		{
			name:        "arithmetic plus chain",
			src:         "package p\n\nfunc f(a, b, c int) int {\n\treturn a + b + c\n}\n",
			mutantType:  arithmeticBinaryType,
			wantMutated: "-",
			want:        []string{"return a + b - c", "return a - b + c"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mutants := generateFromSource(t, tt.src)

			if tt.wantMutated != "" {
				mutants = slices.DeleteFunc(mutants, func(m Mutant) bool { return m.Mutated != tt.wantMutated })
			}

			got := appliedReturns(t, tt.src, mutants, tt.mutantType)
			if !slices.Equal(got, tt.want) {
				t.Errorf("applied mutants = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestApplyMutantToSource_ReturnOperands checks that each result of one return
// statement is mutated on its own, not always the first matching one.
func TestApplyMutantToSource_ReturnOperands(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		src        string
		mutantType string
		want       []string
	}{
		{
			name:       "equal string literals",
			src:        "package p\n\nfunc f() (string, string) {\n\treturn \"x\", \"x\"\n}\n",
			mutantType: returnZeroValueType,
			want:       []string{`return "", "x"`, `return "x", ""`},
		},
		{
			name:       "equal bool literals",
			src:        "package p\n\nfunc f() (bool, bool) {\n\treturn true, true\n}\n",
			mutantType: returnBoolLiteralType,
			want:       []string{"return false, true", "return true, false"},
		},
		{
			name:       "same error twice",
			src:        "package p\n\nfunc f(err error) (error, error) {\n\treturn err, err\n}\n",
			mutantType: errorNilifyType,
			want:       []string{"return nil, err", "return err, nil"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mutants := generateFromSource(t, tt.src)

			got := appliedReturns(t, tt.src, mutants, tt.mutantType)
			if !slices.Equal(got, tt.want) {
				t.Errorf("applied mutants = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestGenerateMutants_StampsNodeIdentity verifies every generated mutant names
// the node it targets: a non-empty NodeType and a span inside the file.
func TestGenerateMutants_StampsNodeIdentity(t *testing.T) {
	t.Parallel()

	src, err := testdataFS.ReadFile("testdata/arithmetic/input.go")
	if err != nil {
		t.Fatalf("failed to read testdata: %v", err)
	}

	for _, m := range generateFromSource(t, string(src)) {
		if m.NodeType == "" || m.StartOffset < 0 || m.EndOffset <= m.StartOffset || m.EndOffset > len(src) {
			t.Errorf("mutant %s has no valid node identity: %+v", m.ID, m)
		}
	}
}

// TestApplyMutantToSource_WithoutNodeIdentity checks the Line:Column fallback
// for mutants that predate NodeType.
func TestApplyMutantToSource_WithoutNodeIdentity(t *testing.T) {
	t.Parallel()

	src := "package p\n\nfunc f(a, b int) int {\n\treturn a + b\n}\n"

	got, err := ApplyMutantToSource([]byte(src), "input.go", Mutant{
		Line: 4, Column: 9, Type: arithmeticBinaryType, Original: "+", Mutated: "-",
	})
	if err != nil {
		t.Fatalf("ApplyMutantToSource: %v", err)
	}

	if !strings.Contains(string(got), "return a - b") {
		t.Errorf("mutant not applied: %s", got)
	}
}

// TestApplyMutantToSource_NoMatchingNode checks that a span naming no node is
// an error rather than a silent fall back to some other node.
func TestApplyMutantToSource_NoMatchingNode(t *testing.T) {
	t.Parallel()

	src := "package p\n\nfunc f(a, b int) int {\n\treturn a + b\n}\n"

	_, err := ApplyMutantToSource([]byte(src), "input.go", Mutant{
		Line: 4, Column: 9, StartOffset: 1, EndOffset: 2, NodeType: "BinaryExpr",
		Type: arithmeticBinaryType, Original: "+", Mutated: "-",
	})
	if err == nil {
		t.Fatal("expected an error for a span that matches no node")
	}
}

// TestGenerateMutants_SkipsSyntacticStatements checks that the communication of
// a select case and the guard of a type switch are not removed: the result
// never compiles (#142). Statements inside the cases still are.
func TestGenerateMutants_SkipsSyntacticStatements(t *testing.T) {
	t.Parallel()

	const src = `package p

func f(ch chan int, x any) {
	select {
	case <-ch:
		println(1)
	case ch <- 2:
		println(2)
	}

	switch x.(type) {
	case int:
		println(3)
	}

	switch v := x.(type) {
	case int:
		println(v)
	}
}
`

	forbidden := []string{"<-ch", "ch <- 2", "x.(type)", "v := x.(type)"}

	removers := []string{expressionRemovalMutatorName, statementRemovalMutatorName, assignmentRemovalMutatorName}

	for _, m := range generateFromSource(t, src) {
		if !slices.ContainsFunc(m.AllMutators(), func(name string) bool { return slices.Contains(removers, name) }) {
			continue
		}

		if text := src[m.StartOffset:m.EndOffset]; slices.Contains(forbidden, text) {
			t.Errorf("%s removes %q, which never compiles", m.Description, text)
		}
	}
}
