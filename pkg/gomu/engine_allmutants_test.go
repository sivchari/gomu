package gomu

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// TestNewEngine_AllMutants checks that RunOptions.AllMutants reaches the
// mutation engine: a < b has three replacements by default and five with it.
func TestNewEngine_AllMutants(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := t.TempDir()
	src := "package m\n\nfunc f(a, b int) bool {\n\treturn a < b\n}\n"

	for name, content := range map[string]string{"go.mod": "module example.com/m\n\ngo 1.21\n", "m.go": src} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, tt := range []struct {
		all  bool
		want int
	}{{false, 3}, {true, 5}} {
		engine, err := NewEngine(&RunOptions{AllMutants: tt.all})
		if err != nil {
			t.Fatalf("NewEngine: %v", err)
		}

		mutants, err := engine.mutator.GenerateMutants(filepath.Join(dir, "m.go"))
		if err != nil {
			t.Fatalf("GenerateMutants: %v", err)
		}

		got := 0

		for _, m := range mutants {
			if m.Type == "conditional_binary" {
				got++
			}
		}

		if got != tt.want {
			t.Errorf("AllMutants=%v: %d conditional mutants of a < b, want %d", tt.all, got, tt.want)
		}
	}
}

// TestRun_AForcedComparisonThatLeavesANameUnusedIsNotViable checks that a
// comparison replaced by false is rejected where its operand or import is then
// unused, although the switched build, which keeps both, compiles.
func TestRun_AForcedComparisonThatLeavesANameUnusedIsNotViable(t *testing.T) {
	project := agentProject(t)
	writeProjectFile(t, project, "limit/limit.go", `package limit

import "math"

// Below reports whether v is under max.
func Below(v, max int) bool {
	limit := max

	ok := v < limit

	return ok
}

// Huge reports whether x is beyond float32.
func Huge(x float64) bool {
	ok := x > math.MaxFloat32

	return ok
}
`)

	run := runProject(t, project, &RunOptions{})
	if run.err != nil {
		t.Fatalf("run: %v\n%s", run.err, run.output)
	}

	seen := 0

	for _, r := range run.summary.Results {
		if r.Mutant.Type != "conditional_binary" || r.Mutant.Mutated != "false" {
			continue
		}

		seen++

		if r.Status != mutation.StatusNotViable {
			t.Errorf("%s in %s = %s, want NOT_VIABLE", r.Mutant.Description, r.Mutant.Function, r.Status)
		}
	}

	if seen != 2 {
		t.Errorf("%d comparisons replaced by false, want 2", seen)
	}
}
