package mutation

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
)

// TestGenerateMutants_TypesFromOtherModules checks that the type of an
// identifier that comes from a module outside the standard library is known,
// so an error variable not named "err" is still recognised as an error.
func TestGenerateMutants_TypesFromOtherModules(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	files := map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.21\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n",
		"m.go": `package m

import "example.com/dep"

func F() error {
	failure := dep.Do()

	return failure
}
`,
		"dep/go.mod": "module example.com/dep\n\ngo 1.21\n",
		"dep/dep.go": "package dep\n\nfunc Do() error { return nil }\n",
	}

	dir := t.TempDir()

	for name, content := range files {
		path := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	path := filepath.Join(dir, "m.go")

	count := func(bc *analysis.BuildContext) int {
		engine, err := New()
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		engine.SetBuildContext(bc)

		mutants, err := engine.GenerateMutants(path)
		if err != nil {
			t.Fatalf("GenerateMutants: %v", err)
		}

		n := 0

		for _, m := range mutants {
			if m.Type == errorNilifyType {
				n++
			}
		}

		return n
	}

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	if got := count(bc); got != 1 {
		t.Errorf("with the loaded packages: %d error_nilify mutants, want 1", got)
	}

	// Without them dep.Do cannot be resolved, so only a variable named err
	// would qualify.
	if got := count(nil); got != 0 {
		t.Errorf("without the loaded packages: %d error_nilify mutants, want 0", got)
	}
}
