package schemata

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

const testGoMod = "module example.com/m\n\ngo 1.22\n"

// loadPackage writes files into a temporary module, loads it and returns the
// typed package of its root together with all mutants of every file.
func loadPackage(t *testing.T, files map[string]string) (*analysis.TypedPackage, string, []Input) {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := t.TempDir()

	if _, ok := files["go.mod"]; !ok {
		files["go.mod"] = testGoMod
	}

	for name, content := range files {
		path := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	engine, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	engine.SetBuildContext(bc)

	var names []string

	for name := range files {
		if filepath.Ext(name) == ".go" && filepath.Base(name) == name {
			names = append(names, name)
		}
	}

	sort.Strings(names)

	var inputs []Input

	var pkg *analysis.TypedPackage

	for _, name := range names {
		path := filepath.Join(dir, name)

		mutants, err := engine.GenerateMutants(path)
		if err != nil {
			t.Fatal(err)
		}

		for _, m := range mutants {
			inputs = append(inputs, Input{Index: len(inputs), Path: path, Mutant: m})
		}

		if p, ok := bc.Package(path); ok {
			pkg = p
		}
	}

	if pkg == nil {
		t.Fatal("no typed package")
	}

	return pkg, dir, inputs
}
