package execution

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// spinLikeMutant is a mutant that PrepareMutation can apply to validGoFileFixture.
func spinLikeMutant(dir string) mutation.Mutant {
	return mutation.Mutant{
		ID:       "prep",
		Type:     "arithmetic_binary",
		FilePath: filepath.Join(dir, "valid.go"),
		Line:     4,
		Column:   9,
		Original: "+",
		Mutated:  "-",
	}
}

func dirExists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

// writeLeftover creates path as a directory holding one file, like a go-build $WORK.
func writeLeftover(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	if err := os.WriteFile(filepath.Join(path, "x"), []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}
