package mutation

import (
	"os"
	"path/filepath"
	"testing"
)

// generationOf writes src, a file of package p without its package clause, and
// returns what the engine generates for it.
func generationOf(t *testing.T, src string) Generation {
	t.Helper()

	path := filepath.Join(t.TempDir(), "input.go")
	if err := os.WriteFile(path, []byte("package p\n\n"+src+"\n"), 0o600); err != nil {
		t.Fatalf("failed to write input: %v", err)
	}

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}

	generation, err := engine.Generate(path)
	if err != nil {
		t.Fatalf("failed to generate mutants: %v", err)
	}

	return generation
}

// TestGenerate_RepeatedTableValues checks that each occurrence can change independently.
func TestGenerate_RepeatedTableValues(t *testing.T) {
	t.Parallel()

	generation := generationOf(t, `var table = []byte{9, 9, 9, 9}`)

	for _, replacement := range []string{"8", "10"} {
		positions := make(map[int]bool)

		for _, m := range generation.Mutants {
			if m.Original == "9" && m.Mutated == replacement {
				positions[m.Column] = true
			}
		}

		if len(positions) != 4 {
			t.Errorf("9 -> %s appears at %d positions, want 4", replacement, len(positions))
		}
	}
}
