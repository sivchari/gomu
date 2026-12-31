// Package ownbuild supports test fixtures and their independently built reference results.
// The testdata directory keeps the fixture code out of mutation target discovery.
package ownbuild

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// GoMod is the default module declaration for fixture packages.
const GoMod = "module example.com/m\n\ngo 1.22\n"

// TimeLimit ends fixture mutants that loop or block for good.
const TimeLimit = "3s"

// BuildSlots bounds the fixture builds that the parallel tests run at once,
// each of which links a binary. The bound has a ceiling because gomu runs
// several of these test processes side by side.
var BuildSlots = make(chan struct{}, max(3, min(runtime.GOMAXPROCS(0), 8)))

// Input identifies a mutant in a loaded fixture.
type Input struct {
	Index  int
	Path   string
	Mutant mutation.Mutant
}

// LoadPackage writes a test module and loads its package and mutants.
func LoadPackage(t *testing.T, files map[string]string) (*analysis.TypedPackage, string, []Input) {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := t.TempDir()

	if _, ok := files["go.mod"]; !ok {
		files["go.mod"] = GoMod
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

// LineOf returns the 1-based line of the first line of src that contains
// needle.
func LineOf(t *testing.T, src, needle string) int {
	t.Helper()

	for i, line := range strings.Split(src, "\n") {
		if strings.Contains(line, needle) {
			return i + 1
		}
	}

	t.Fatalf("no line contains %q", needle)

	return 0
}
