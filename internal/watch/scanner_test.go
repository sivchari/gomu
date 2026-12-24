package watch

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func write(t *testing.T, root, name, content string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// touch gives the file a modification time it has not had.
func touch(t *testing.T, root, name string, at time.Time) {
	t.Helper()

	if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(name)), at, at); err != nil {
		t.Fatal(err)
	}
}

func TestScanner_WatchedFiles(t *testing.T) {
	root := t.TempDir()

	watched := []string{
		"go.mod", "go.sum", "go.work", "a.go", "a_test.go", "pkg/b.go",
		"pkg/testdata/in.txt", "pkg/testdata/_case/x.golden", "pkg/testdata/src.go",
	}
	ignored := []string{
		"README.md", "page.tmpl", ".gomu/results.json", ".git/x.go", "_tools/x.go",
		"vendor/v/v.go", "node_modules/m/m.go", ".#a.go", "_a.go", "pkg/testdata/.swp",
	}

	for _, name := range slices.Concat(watched, ignored) {
		write(t, root, name, "x")
	}

	got := slices.Sorted(maps.Keys(NewScanner(root).Scan()))

	slices.Sort(watched)

	if !slices.Equal(got, watched) {
		t.Errorf("watched %v, want %v", got, watched)
	}
}

func TestScanner_Changes(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.go", "package a")

	s := NewScanner(root)
	before := s.Scan()
	later := time.Now().Add(time.Hour)

	touch(t, root, "a.go", later)

	if d := before.Diff(s.Scan()); len(d) != 0 {
		t.Errorf("a file saved as it was counts as changed: %v", d)
	}

	// The same size, so only the time says that it was written.
	write(t, root, "a.go", "package b")
	touch(t, root, "a.go", later.Add(time.Hour))

	if d := before.Diff(s.Scan()); !slices.Equal(d, []string{"a.go"}) {
		t.Errorf("edit: changed %v", d)
	}

	write(t, root, "new.go", "package a")

	if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
		t.Fatal(err)
	}

	if d := before.Diff(s.Scan()); !slices.Equal(d, []string{"a.go", "new.go"}) {
		t.Errorf("remove and create: changed %v", d)
	}
}

func TestScanner_Add(t *testing.T) {
	root := t.TempDir()
	write(t, root, "tmpl/page.tmpl", "one")

	s := NewScanner(root)
	if got := s.Scan(); len(got) != 0 {
		t.Fatalf("watched %v before it was added", got)
	}

	page := filepath.Join(root, "tmpl", "page.tmpl")

	added := s.Add([]string{page, filepath.Join(root, "missing")})
	if got := slices.Collect(maps.Keys(added)); !slices.Equal(got, []string{"tmpl/page.tmpl"}) {
		t.Fatalf("added %v", got)
	}

	if again := s.Add([]string{page}); len(again) != 0 {
		t.Errorf("added a second time: %v", again)
	}

	before := s.Scan()

	write(t, root, "tmpl/page.tmpl", "three")

	if d := before.Diff(s.Scan()); !slices.Equal(d, []string{"tmpl/page.tmpl"}) {
		t.Errorf("changed %v", d)
	}
}
