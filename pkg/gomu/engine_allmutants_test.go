package gomu

import (
	"os"
	"path/filepath"
	"testing"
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
