package compilecheck

import (
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
)

const goMod = "module example.com/m\n\ngo 1.21\n"

// loadModule writes files (plus a go.mod unless one is given) into a temp
// directory, loads it and returns the directory and its Checker.
func loadModule(t *testing.T, files map[string]string) (string, *Checker) {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := t.TempDir()

	if _, ok := files["go.mod"]; !ok {
		files["go.mod"] = goMod
	}

	for name, content := range files {
		path := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	// Resolve symlinks (macOS temp dirs) so paths match what the Go tool reports.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatalf("LoadBuildContext: %v", err)
	}

	return dir, New(bc)
}

const base = `package m

import (
	"errors"
	"strings"
)

func Sign(x int) int {
	if x > 0 {
		return 1
	}

	return -1
}

func Fail(s string) error {
	err := errors.New(strings.ToUpper(s))

	return err
}

func Kind(x int) string {
	switch x {
	case 1:
		return "one"
	case 2:
		return "two"
	}

	return ""
}
`

func TestChecker_Check(t *testing.T) {
	dir, checker := loadModule(t, map[string]string{"m.go": base})
	path := filepath.Join(dir, "m.go")

	tests := []struct {
		name string
		edit func(string) string
		want Verdict
		// msg is a substring of the type error, for Fails.
		msg string
	}{
		{
			name: "unchanged source compiles",
			edit: func(s string) string { return s },
			want: Compiles,
		},
		{
			name: "valid mutation compiles",
			edit: func(s string) string { return strings.Replace(s, "x > 0", "x >= 0", 1) },
			want: Compiles,
		},
		{
			name: "missing return",
			edit: func(s string) string {
				return strings.Replace(s, "\tif x > 0 {\n\t\treturn 1\n\t}\n\n\treturn -1\n", "\tif x > 0 {\n\t\treturn 1\n\t}\n", 1)
			},
			want: Fails,
			msg:  "missing return",
		},
		{
			name: "declared and not used",
			edit: func(s string) string { return strings.Replace(s, "return err\n", "return nil\n", 1) },
			want: Fails,
			msg:  "declared and not used",
		},
		{
			name: "imported and not used",
			edit: func(s string) string { return strings.Replace(s, "errors.New(strings.ToUpper(s))", "errors.New(s)", 1) },
			want: Fails,
			msg:  "imported and not used",
		},
		{
			name: "duplicate case",
			edit: func(s string) string { return strings.Replace(s, "case 2:", "case 1:", 1) },
			want: Fails,
			msg:  "duplicate case",
		},
		{
			name: "wrong type",
			edit: func(s string) string { return strings.Replace(s, `return "one"`, "return 1", 1) },
			want: Fails,
			msg:  "cannot use",
		},
		{
			name: "emptied select communication does not parse",
			edit: func(s string) string {
				return s + "\nfunc Wait(ch chan int) {\n\tselect {\n\tcase :\n\t}\n}\n"
			},
			want: Fails,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := checker.Check(path, []byte(tt.edit(base)))
			if got.Verdict != tt.want {
				t.Fatalf("Check() = %v (%q), want %v", got.Verdict, got.Message, tt.want)
			}

			if !strings.Contains(got.Message, tt.msg) {
				t.Errorf("message %q does not contain %q", got.Message, tt.msg)
			}
		})
	}
}

// TestChecker_Check_ModuleDependency checks a package that imports another
// module the standard importer cannot resolve.
func TestChecker_Check_ModuleDependency(t *testing.T) {
	const caller = `package m

import "example.com/dep"

func Total(x dep.Counter) int {
	return x.Count() + 1
}
`

	dir, checker := loadModule(t, map[string]string{
		"go.mod":         "module example.com/m\n\ngo 1.21\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n",
		"m.go":           caller,
		"dep/go.mod":     "module example.com/dep\n\ngo 1.21\n",
		"dep/dep.go":     "package dep\n\ntype Counter struct{ n int }\n\nfunc (c Counter) Count() int { return c.n }\n",
		"other/other.go": "package other\n",
	})
	path := filepath.Join(dir, "m.go")

	if got := checker.Check(path, []byte(caller)); got.Verdict != Compiles {
		t.Fatalf("original = %v (%q), want Compiles", got.Verdict, got.Message)
	}

	got := checker.Check(path, []byte(strings.Replace(caller, "x.Count() + 1", `x.Count() + "1"`, 1)))
	if got.Verdict != Fails {
		t.Fatalf("mismatched types = %v (%q), want Fails", got.Verdict, got.Message)
	}

	got = checker.Check(path, []byte(strings.Replace(caller, "x.Count()", "x.Missing()", 1)))
	if got.Verdict != Fails || !strings.Contains(got.Message, "Missing") {
		t.Fatalf("missing method = %v (%q), want Fails naming Missing", got.Verdict, got.Message)
	}
}

// TestChecker_Check_SamePackageFiles checks that the other files of the
// package are part of the check, so a mutant cannot hide behind them.
func TestChecker_Check_SamePackageFiles(t *testing.T) {
	dir, checker := loadModule(t, map[string]string{
		"a.go": "package m\n\nfunc A() int { return helper() }\n",
		"b.go": "package m\n\nfunc helper() int { return 1 }\n",
	})
	path := filepath.Join(dir, "a.go")

	if got := checker.Check(path, []byte("package m\n\nfunc A() int { return helper() }\n")); got.Verdict != Compiles {
		t.Fatalf("original = %v (%q), want Compiles", got.Verdict, got.Message)
	}

	if got := checker.Check(path, []byte("package m\n\nfunc A() string { return helper() }\n")); got.Verdict != Fails {
		t.Fatalf("mismatch with b.go = %v (%q), want Fails", got.Verdict, got.Message)
	}
}

func TestChecker_Check_Unknown(t *testing.T) {
	t.Run("nil build context", func(t *testing.T) {
		if got := New(nil).Check("/x/a.go", []byte("package m\n")); got.Verdict != Unknown {
			t.Errorf("Check() = %v, want Unknown", got.Verdict)
		}
	})

	t.Run("file outside the loaded packages", func(t *testing.T) {
		dir, checker := loadModule(t, map[string]string{"m.go": "package m\n"})

		if got := checker.Check(filepath.Join(dir, "nowhere", "x.go"), []byte("package m\n")); got.Verdict != Unknown {
			t.Errorf("Check() = %v, want Unknown", got.Verdict)
		}
	})

	t.Run("package broken before mutation", func(t *testing.T) {
		dir, checker := loadModule(t, map[string]string{"m.go": "package m\n\nfunc F() int { return \"x\" }\n"})

		if got := checker.Check(filepath.Join(dir, "m.go"), []byte("package m\n\nfunc F() int { return 1 }\n")); got.Verdict != Unknown {
			t.Errorf("Check() = %v (%q), want Unknown", got.Verdict, got.Message)
		}
	})
}

// TestChecker_Check_Concurrent exercises one Checker from many goroutines;
// run under -race it checks the shared package is not modified.
func TestChecker_Check_Concurrent(t *testing.T) {
	dir, checker := loadModule(t, map[string]string{"m.go": base})
	path := filepath.Join(dir, "m.go")

	for range 16 {
		t.Run("", func(t *testing.T) {
			t.Parallel()

			if got := checker.Check(path, []byte(base)); got.Verdict != Compiles {
				t.Errorf("Check() = %v (%q), want Compiles", got.Verdict, got.Message)
			}

			if got := checker.Check(path, []byte(strings.Replace(base, "return err\n", "return nil\n", 1))); got.Verdict != Fails {
				t.Errorf("Check() = %v (%q), want Fails", got.Verdict, got.Message)
			}
		})
	}
}

// TestChecker_Check_ConcurrentLeavesFileSetUnchanged runs many checks of
// different files of one package at once, and verifies each verdict and that
// the shared file set holds only the original files afterwards.
func TestChecker_Check_ConcurrentLeavesFileSetUnchanged(t *testing.T) {
	const other = "package m\n\nfunc Double(x int) int { return x * 2 }\n"

	dir, checker := loadModule(t, map[string]string{"m.go": base, "other.go": other})

	pkg, err := checker.bc.LoadPackage(filepath.Join(dir, "m.go"))
	if err != nil {
		t.Fatalf("LoadPackage: %v", err)
	}

	count := func() int {
		n := 0

		pkg.Fset.Iterate(func(*token.File) bool {
			n++

			return true
		})

		return n
	}

	before := count()

	var wg sync.WaitGroup

	for i := range 32 {
		wg.Go(func() {
			path, src, bad := filepath.Join(dir, "m.go"), base, strings.Replace(base, "return err\n", "return nil\n", 1)
			if i%2 == 1 {
				path, src, bad = filepath.Join(dir, "other.go"), other, strings.Replace(other, "x * 2", "\"x\"", 1)
			}

			for range 4 {
				if got := checker.Check(path, []byte(src)); got.Verdict != Compiles {
					t.Errorf("Check(%s) = %v (%q), want Compiles", filepath.Base(path), got.Verdict, got.Message)
				}

				if got := checker.Check(path, []byte(bad)); got.Verdict != Fails {
					t.Errorf("Check(%s, bad) = %v (%q), want Fails", filepath.Base(path), got.Verdict, got.Message)
				}
			}
		})
	}

	wg.Wait()

	if after := count(); after != before {
		t.Errorf("file set holds %d files after the checks, want %d", after, before)
	}
}
