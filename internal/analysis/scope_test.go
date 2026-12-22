package analysis

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeTree writes files under a new directory and returns it, resolved of
// symlinks so that it compares equal to what git and the go command report.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	writeInto(t, dir, files)

	return dir
}

func writeInto(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// relFiles returns files relative to root, with slashes, sorted.
func relFiles(root string, files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, filepath.ToSlash(GetRelativePath(root, f)))
	}

	slices.Sort(out)

	return out
}

func patternFixture() map[string]string {
	return map[string]string{
		"go.mod":             "module example.com/m\n\ngo 1.22\n",
		"root.go":            "package m\n",
		"root_test.go":       "package m\n",
		"a/a.go":             "package a\n",
		"a/sub/s.go":         "package sub\n",
		"b/b.go":             "package b\n",
		".hidden/h.go":       "package h\n",
		"testdata/t/t.go":    "package t\n",
		"vendor/dep/dep.go":  "package dep\n",
		"docs/readme.md":     "docs\n",
		"a/testdata/fix.go":  "package fix\n",
		"b/b_extra_test.go":  "package b\n",
		"a/sub/sub_test.go":  "package sub\n",
		"other/unrelated.go": "package other\n",
	}
}

// filesOf returns the files a run of the patterns covers without comparing
// with anything.
func filesOf(t *testing.T, root string, patterns ...string) []string {
	t.Helper()

	scope, err := ResolveScope(patterns, nil, nil)
	if err != nil {
		t.Fatalf("ResolveScope(%q): %v", patterns, err)
	}

	a, err := NewIncrementalAnalyzer(scope.Dir(), false, "")
	if err != nil {
		t.Fatal(err)
	}

	a.SetScope(scope)

	files, err := a.GetFilesNeedingUpdate()
	if err != nil {
		t.Fatal(err)
	}

	return relFiles(root, files)
}

func TestResolveScope_GoPackagePatterns(t *testing.T) {
	root := writeTree(t, patternFixture())
	t.Chdir(root)

	all := []string{"a/a.go", "a/sub/s.go", "b/b.go", "other/unrelated.go", "root.go"}

	tests := []struct {
		patterns []string
		want     []string
	}{
		{nil, all},
		{[]string{"./..."}, all},
		{[]string{"..."}, all},
		{[]string{"."}, []string{"root.go"}},
		{[]string{root}, []string{"root.go"}},
		{[]string{"./a"}, []string{"a/a.go"}},
		{[]string{"a/"}, []string{"a/a.go"}},
		{[]string{"./a/..."}, []string{"a/a.go", "a/sub/s.go"}},
		{[]string{"./a", "./b"}, []string{"a/a.go", "b/b.go"}},
		{[]string{"./a/...", "a/sub/s.go"}, []string{"a/a.go", "a/sub/s.go"}},
		{[]string{"b/b.go", "root.go"}, []string{"b/b.go", "root.go"}},
		{[]string{"example.com/m/a"}, []string{"a/a.go"}},
		{[]string{"example.com/m/a/..."}, []string{"a/a.go", "a/sub/s.go"}},
		{[]string{"example.com/m"}, []string{"root.go"}},
		{[]string{"./testdata/t"}, []string{"testdata/t/t.go"}},
		{[]string{"./testdata/..."}, []string{"testdata/t/t.go"}},
		{[]string{"testdata/t/t.go"}, []string{"testdata/t/t.go"}},
	}

	for _, tt := range tests {
		t.Run(strings.ReplaceAll(strings.Join(tt.patterns, " "), root, "ROOT"), func(t *testing.T) {
			if got := filesOf(t, root, tt.patterns...); !slices.Equal(got, tt.want) {
				t.Errorf("patterns %q cover %v, want %v", tt.patterns, got, tt.want)
			}
		})
	}
}

func TestResolveScope_DefaultsToTheModuleFromASubdirectory(t *testing.T) {
	root := writeTree(t, patternFixture())
	t.Chdir(filepath.Join(root, "a"))

	if got := filesOf(t, root); len(got) != 5 {
		t.Errorf("no pattern covers %v, want the whole module", got)
	}

	if got := filesOf(t, root, "../b"); !slices.Equal(got, []string{"b/b.go"}) {
		t.Errorf("../b covers %v", got)
	}
}

func TestResolveScope_Errors(t *testing.T) {
	files := patternFixture()
	files["nested/go.mod"] = "module example.com/nested\n\ngo 1.22\n"
	files["nested/n.go"] = "package n\n"

	root := writeTree(t, files)
	t.Chdir(root)

	tests := []struct {
		patterns []string
		want     string
	}{
		{[]string{"./missing"}, "does not exist"},
		{[]string{"missing.go"}, "does not exist"},
		{[]string{"./root_test.go"}, "test file"},
		{[]string{"docs/readme.md"}, "not a Go file"},
		{[]string{"fmt"}, "not part of the module"},
		{[]string{"example.com/m/nope"}, "example.com/m/nope"},
		{[]string{"./a", "./nested"}, "more than one module"},
	}

	for _, tt := range tests {
		_, err := ResolveScope(tt.patterns, nil, nil)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("ResolveScope(%q) = %v, want an error with %q", tt.patterns, err, tt.want)
		}
	}
}

// A run in a subdirectory of a repository finds what changed there: git names
// files relative to the repository root unless asked otherwise.
func TestIncrementalAnalyzer_SubdirectoryOfARepository(t *testing.T) {
	root := writeTree(t, patternFixture())
	git := initUnsignedRepo(t, root)
	commitFiles(t, root, git, nil)
	git("checkout", "-b", "feature")
	commitFiles(t, root, git, map[string]string{"a/a.go": "package a // changed\n"})
	t.Chdir(root)

	for _, pattern := range []string{"./a", "./a/...", "a/a.go"} {
		scope, err := ResolveScope([]string{pattern}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}

		a, err := NewIncrementalAnalyzer(scope.Dir(), true, "main")
		if err != nil {
			t.Fatal(err)
		}

		a.SetScope(scope)

		files, err := a.GetFilesNeedingUpdate()
		if err != nil {
			t.Fatalf("%s: %v", pattern, err)
		}

		if got := relFiles(root, files); !slices.Equal(got, []string{"a/a.go"}) {
			t.Errorf("%s: files = %v, want a/a.go", pattern, got)
		}
	}
}

// Directories the go command leaves out of "..." are not mutated unless a
// pattern names them.
func TestResolveScope_LeavesOutWhatGoLeavesOut(t *testing.T) {
	files := patternFixture()
	files["_examples/e/e.go"] = "package e\n"
	files["a/_wip/w.go"] = "package w\n"
	files["nested/go.mod"] = "module example.com/nested\n\ngo 1.22\n"
	files["nested/n.go"] = "package n\n"
	files["nested/deep/d.go"] = "package d\n"

	root := writeTree(t, files)
	git := initUnsignedRepo(t, root)
	commitFiles(t, root, git, nil)
	t.Chdir(root)

	all := []string{"a/a.go", "a/sub/s.go", "b/b.go", "other/unrelated.go", "root.go"}

	for _, patterns := range [][]string{nil, {"./..."}} {
		if got := filesOf(t, root, patterns...); !slices.Equal(got, all) {
			t.Errorf("patterns %q cover %v, want %v", patterns, got, all)
		}
	}

	for pattern, want := range map[string][]string{
		"./_examples/...":  {"_examples/e/e.go"},
		"./_examples/e":    {"_examples/e/e.go"},
		"./a/_wip":         {"a/_wip/w.go"},
		"./nested/...":     {"nested/deep/d.go", "nested/n.go"},
		"nested/deep/d.go": {"nested/deep/d.go"},
	} {
		if got := filesOf(t, root, pattern); !slices.Equal(got, want) {
			t.Errorf("%s covers %v, want %v", pattern, got, want)
		}
	}

	// The same holds for the files changed against a branch.
	git("checkout", "-b", "feature")

	changed := map[string]string{}

	for name, content := range files {
		if strings.HasSuffix(name, ".go") {
			changed[name] = content + "// changed\n"
		}
	}

	commitFiles(t, root, git, changed)

	scope, err := ResolveScope(nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	a, err := NewIncrementalAnalyzer(scope.Dir(), true, "main")
	if err != nil {
		t.Fatal(err)
	}

	a.SetScope(scope)

	got, err := a.GetFilesNeedingUpdate()
	if err != nil {
		t.Fatal(err)
	}

	if rel := relFiles(root, got); !slices.Equal(rel, all) {
		t.Errorf("changed files = %v, want %v", rel, all)
	}
}
