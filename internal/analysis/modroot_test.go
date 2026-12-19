package analysis

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindModuleRoot(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "a", "b")

	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{root, nested} {
		if got := FindModuleRoot(dir); got != root {
			t.Errorf("FindModuleRoot(%s) = %q, want %q", dir, got, root)
		}
	}
}
