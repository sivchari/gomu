package analysis

import (
	"go/types"
	"os"
	"path/filepath"
	"testing"
)

// loadWithUnreadableExports loads the package of a.go in a module of files
// with an importer that fails the way the gc importer does on export data of a
// newer Go: by panicking.
func loadWithUnreadableExports(t *testing.T, files map[string]string) *TypedPackage {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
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

	bc, err := LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	bc.typed.importer = importerFunc(func(string) (*types.Package, error) {
		panic("export data version 99 is greater than maximum supported version 2")
	})

	pkg, err := bc.LoadPackage(filepath.Join(dir, "a.go"))
	if err != nil {
		t.Fatal(err)
	}

	return pkg
}

func TestLoadPackage_UnreadableExportDataIsReadFromSources(t *testing.T) {
	t.Parallel()

	pkg := loadWithUnreadableExports(t, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n",
		"a.go": "package m\n\nimport (\n\t\"fmt\"\n\t\"math/rand/v2\"\n\t\"net/url\"\n\n\t\"example.com/m/internal/dep\"\n)\n\n" +
			"func A() string {\n\tu, _ := url.Parse(\"x\")\n\n\treturn fmt.Sprint(dep.Max(rand.IntN(2), 1), u)\n}\n",
		"internal/dep/dep.go": "package dep\n\nimport \"cmp\"\n\nfunc Max[T cmp.Ordered](a, b T) T { return max(a, b) }\n",
	})

	if !pkg.Clean {
		t.Error("the package does not check against the sources of its dependencies")
	}

	if pkg.OutdatedGo != "" {
		t.Errorf("a package that checks needs no other build of gomu, got %q", pkg.OutdatedGo)
	}

	imported, err := pkg.Import("example.com/m/internal/dep")
	if err != nil || imported.Scope().Lookup("Max") == nil {
		t.Errorf("Import of a dependency: %v, %v", imported, err)
	}
}

func TestLoadPackage_UnreadableExportDataAndAnUncheckedPackageNameTheGoOfTheBuild(t *testing.T) {
	t.Parallel()

	// An unused variable is an error of the type check, as a use of something
	// newer than it knows would be.
	pkg := loadWithUnreadableExports(t, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n",
		"a.go":   "package m\n\nimport \"fmt\"\n\nfunc A() {\n\tx := 1\n\tfmt.Println()\n}\n",
	})

	if pkg.Clean || pkg.OutdatedGo != ownLanguageVersion() {
		t.Errorf("Clean %v, OutdatedGo %q, want false and %q", pkg.Clean, pkg.OutdatedGo, ownLanguageVersion())
	}
}

func TestCheckedVersion_IsNoNewerThanTheTypeChecker(t *testing.T) {
	t.Parallel()

	own := ownLanguageVersion()

	for v, want := range map[string]string{
		"": "", "go1.13": "go1.13", "go1.99": own, "go1.99.1": own, own + ".9": own + ".9",
	} {
		if got := checkedVersion(v); got != want {
			t.Errorf("checkedVersion(%q) = %q, want %q", v, got, want)
		}
	}
}
