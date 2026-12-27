package mutation

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	jsonv2 "github.com/goccy/go-json/v2"
	"github.com/sivchari/gomu/internal/jsonopt"
)

// TestGenerateMutants_MergesIdenticalMutants checks that mutants of different
// mutators that rewrite a file into the same source become one mutant that
// names every mutator.
func TestGenerateMutants_MergesIdenticalMutants(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		// typ is the Type of the mutant that must carry the merged mutators.
		typ  string
		want []string
	}{
		{
			name: "return and string literal",
			src:  "package p\n\nfunc Type() string {\n\treturn \"x\"\n}\n",
			typ:  returnZeroValueType,
			want: []string{returnMutatorName, stringLiteralMutatorName},
		},
		{
			name: "return and boundary value",
			src:  "package p\n\nfunc One() int {\n\treturn 1\n}\n",
			typ:  returnZeroValueType,
			want: []string{returnMutatorName, boundaryValueMutatorName},
		},
		{
			name: "empty block and statement removal",
			// The condition is no comparison: n > 0 becoming false is merged
			// with the branch mutator's, which would be a second merge here.
			src:  "package p\n\nfunc F(n int, ok bool) {\n\tif ok {\n\t\tn++\n\t}\n}\n",
			typ:  emptyBlockType,
			want: []string{emptyBlockMutatorName, statementRemovalMutatorName},
		},
		{
			name: "empty block and expression removal",
			src:  "package p\n\nfunc F() {\n\tfor {\n\t\tprintln()\n\t}\n}\n",
			typ:  emptyBlockType,
			want: []string{emptyBlockMutatorName, expressionRemovalMutatorName},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mutants := generateFromSource(t, tt.src)

			var merged []Mutant

			for _, m := range mutants {
				if len(m.Mutators) > 0 {
					merged = append(merged, m)
				}
			}

			if len(merged) != 1 {
				t.Fatalf("got %d merged mutants, want 1: %+v", len(merged), merged)
			}

			if merged[0].Type != tt.typ {
				t.Errorf("merged mutant has Type %q, want %q", merged[0].Type, tt.typ)
			}

			if !slices.Equal(merged[0].Mutators, tt.want) || merged[0].Mutator != tt.want[0] {
				t.Errorf("Mutator = %q, Mutators = %q, want %q", merged[0].Mutator, merged[0].Mutators, tt.want)
			}

			if !slices.Equal(merged[0].AllMutators(), tt.want) {
				t.Errorf("AllMutators() = %q, want %q", merged[0].AllMutators(), tt.want)
			}
		})
	}
}

// TestGenerateMutants_MergedMutantCountsOnce checks that the merged mutants
// are gone from the list, not just labelled: `return "x"` yields one mutant
// that empties the string, not a return mutant and a literal mutant.
func TestGenerateMutants_MergedMutantCountsOnce(t *testing.T) {
	t.Parallel()

	mutants := generateFromSource(t, "package p\n\nfunc Type() string {\n\treturn \"x\"\n}\n")

	emptied := 0

	for _, m := range mutants {
		if m.Mutated == `""` {
			emptied++
		}
	}

	if emptied != 1 {
		t.Errorf("%d mutants replace \"x\" with \"\", want 1: %+v", emptied, mutants)
	}
}

// TestGenerateMutants_NoDuplicateSources checks, over the whole testdata
// corpus, that no two generated mutants of a file produce the same source, and
// that IDs stay unique after merging.
func TestGenerateMutants_NoDuplicateSources(t *testing.T) {
	t.Parallel()

	entries, err := fs.ReadDir(testdataFS, "testdata")
	if err != nil {
		t.Fatalf("failed to read testdata: %v", err)
	}

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		path := filepath.Join("testdata", entry.Name(), "input.go")

		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("failed to read %s: %v", path, err)
		}

		mutants, err := engine.GenerateMutants(path)
		if err != nil {
			t.Fatalf("failed to generate mutants for %s: %v", path, err)
		}

		seen := make(map[string]string)
		ids := make(map[string]string)

		for i, m := range mutants {
			if !idPattern.MatchString(m.ID) {
				t.Errorf("%s: mutant %d has ID %q, want %d hex characters", entry.Name(), i, m.ID, idLength)
			}

			if prev, dup := ids[m.ID]; dup {
				t.Errorf("%s: %q and %q share the ID %s", entry.Name(), prev, m.Description, m.ID)
			}

			ids[m.ID] = m.Description

			out, err := ApplyMutantToSource(src, path, m)
			if err != nil {
				t.Errorf("%s: %s: %v", entry.Name(), m.Description, err)

				continue
			}

			if prev, dup := seen[string(out)]; dup {
				t.Errorf("%s: %q and %q produce the same source", entry.Name(), prev, m.Description)
			}

			seen[string(out)] = m.Description
		}
	}
}

func TestMutant_MutatorLabelAndJSON(t *testing.T) {
	t.Parallel()

	merged := Mutant{Mutator: "return", Mutators: []string{"return", "string_literal"}, StartOffset: 3, EndOffset: 9, NodeType: "ReturnStmt"}
	single := Mutant{Mutator: "arithmetic"}

	if got := merged.MutatorLabel(); got != "return+string_literal" {
		t.Errorf("merged MutatorLabel() = %q", got)
	}

	if got := single.MutatorLabel(); got != "arithmetic" {
		t.Errorf("single MutatorLabel() = %q", got)
	}

	data, err := jsonv2.Marshal(merged, jsonopt.Write)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	for _, want := range []string{`"mutators":["return","string_literal"]`, `"startOffset":3`, `"endOffset":9`, `"nodeType":"ReturnStmt"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("JSON %s lacks %s", data, want)
		}
	}

	data, err = jsonv2.Marshal(single, jsonopt.Write)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	if strings.Contains(string(data), "mutators") {
		t.Errorf("JSON %s should omit mutators for an unmerged mutant", data)
	}
}
