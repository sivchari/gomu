package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildContext_Package(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := copyFixture(t, "buildtags")

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	bc, err := LoadBuildContext(dir, []string{"-tags=unit"}, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	pkg, ok := bc.Package(filepath.Join(dir, "active.go"))
	if !ok {
		t.Fatal("active.go: no typed package")
	}

	if !pkg.Clean {
		t.Error("package should type-check cleanly")
	}

	if len(pkg.Files) != 1 {
		t.Errorf("package has %d files, want only the active one", len(pkg.Files))
	}

	if i, ok := pkg.Index(filepath.Join(dir, "active.go")); !ok || i != 0 {
		t.Errorf("Index(active.go) = %d, %v", i, ok)
	}

	if len(pkg.Info.Types) == 0 || pkg.Types == nil {
		t.Error("type information was not recorded")
	}

	again, _ := bc.Package(filepath.Join(dir, "active.go"))
	if again != pkg {
		t.Error("the package must be loaded once and shared")
	}

	// inactive.go is excluded by the build tags, so it has no package.
	if _, ok := bc.Package(filepath.Join(dir, "inactive.go")); ok {
		t.Error("inactive.go: got a typed package for a file outside the build")
	}

	if _, ok := (*BuildContext)(nil).Package(filepath.Join(dir, "active.go")); ok {
		t.Error("nil BuildContext must have no packages")
	}

	// A caller that has to fall back wants to say why.
	_, err = bc.LoadPackage(filepath.Join(dir, "inactive.go"))
	if err == nil || !strings.Contains(err.Error(), "not part of the active build") {
		t.Errorf("LoadPackage(inactive.go) error = %v, want the reason", err)
	}
}

func TestBuildContext_Package_Unclean(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := t.TempDir()

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	for name, content := range map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.21\n",
		"m.go":   "package m\n\nfunc F() int { return \"x\" }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	bc, err := LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	pkg, ok := bc.Package(filepath.Join(dir, "m.go"))
	if !ok {
		t.Fatal("a package with type errors still yields partial type information")
	}

	if pkg.Clean {
		t.Error("package with a type error must not be Clean")
	}
}
