package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// write creates the files of the tree at root.
func write(t *testing.T, root string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		path := filepath.Join(root, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// contents returns every file, directory and link below root with what it
// holds.
func contents(t *testing.T, root string) map[string]string {
	t.Helper()

	got := map[string]string{}

	//nolint:wrapcheck // The walk's errors only fail the test.
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		got[filepath.ToSlash(rel)] = info.Mode().String()

		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			got[filepath.ToSlash(rel)] += " " + target

			return err
		case d.Type().IsRegular():
			data, err := os.ReadFile(path)
			got[filepath.ToSlash(rel)] += " " + string(data)

			return err
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return got
}

func project(t *testing.T) string {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	write(t, root, map[string]string{
		"go.mod":            "module example.com/m\n",
		"a.go":              "package m\n",
		"testdata/golden":   "want",
		"testdata/sub/deep": "deep",
		".git/HEAD":         "ref",
		".gomu/results":     "{}",
	})

	return root
}

func copyOf(t *testing.T, src string) *Tree {
	t.Helper()

	tree, err := Copy(src, filepath.Join(t.TempDir(), "copy"), "")
	if err != nil {
		t.Fatal(err)
	}

	return tree
}

func TestCopy_HoldsTheFilesAndLeavesOutVersionControl(t *testing.T) {
	t.Parallel()

	tree := copyOf(t, project(t))

	want := []string{".", "a.go", "go.mod", "testdata", "testdata/golden", "testdata/sub", "testdata/sub/deep"}

	got := make([]string, 0, len(want))
	for p := range contents(t, tree.Dir()) {
		got = append(got, p)
	}

	slices.Sort(got)

	if !slices.Equal(got, want) {
		t.Errorf("the copy holds %v, want %v", got, want)
	}
}

func TestReset_UndoesWhatAProcessWrote(t *testing.T) {
	t.Parallel()

	src := project(t)

	//nolint:wrapcheck // The errors of the changes only fail the test.
	tests := map[string]struct {
		change func(dir string) error
		dirty  bool
	}{
		"nothing": {func(string) error { return nil }, false},
		"a file made and removed": {func(dir string) error {
			path := filepath.Join(dir, "tmp")
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				return err
			}

			return os.Remove(path)
		}, false},
		"a new file": {func(dir string) error { return os.WriteFile(filepath.Join(dir, "testdata", "new"), nil, 0o600) }, true},
		"a new tree": {func(dir string) error { return os.MkdirAll(filepath.Join(dir, "x", "y"), 0o750) }, true},
		"a changed file": {func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "testdata", "golden"), []byte("got!"), 0o600)
		}, true},
		"a removed file": {func(dir string) error { return os.Remove(filepath.Join(dir, "a.go")) }, true},
		"a removed tree": {func(dir string) error { return os.RemoveAll(filepath.Join(dir, "testdata")) }, true},
		"a renamed file": {func(dir string) error { return os.Rename(filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")) }, true},
		"a file made a directory": {func(dir string) error {
			if err := os.Remove(filepath.Join(dir, "a.go")); err != nil {
				return err
			}

			return os.MkdirAll(filepath.Join(dir, "a.go", "x"), 0o750)
		}, true},
		"a changed mode": {func(dir string) error { return os.Chmod(filepath.Join(dir, "a.go"), 0o400) }, true},
		"a directory without permissions": {func(dir string) error {
			if err := os.WriteFile(filepath.Join(dir, "testdata", "new"), nil, 0o600); err != nil {
				return err
			}

			return os.Chmod(filepath.Join(dir, "testdata"), 0)
		}, true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if runtime.GOOS == "windows" && (name == "a changed mode" || name == "a directory without permissions") {
				t.Skip("Windows has no such permissions")
			}

			tree := copyOf(t, src)
			want := contents(t, tree.Dir())

			if err := tt.change(tree.Dir()); err != nil {
				t.Fatal(err)
			}

			dirty, err := tree.Reset(".")
			if err != nil {
				t.Fatal(err)
			}

			if dirty != tt.dirty {
				t.Errorf("Reset reports %v, want %v", dirty, tt.dirty)
			}

			if got := contents(t, tree.Dir()); !equal(got, want) {
				t.Errorf("the copy holds %v, want %v", got, want)
			}

			if again, err := tree.Reset("."); err != nil || again {
				t.Errorf("a second Reset: %v, %v, want false, nil", again, err)
			}
		})
	}
}

func equal(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}

	for k, v := range a {
		if b[k] != v {
			return false
		}
	}

	return true
}

func TestCopy_NoLinkOfTheCopyLeadsIntoTheSource(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("making links needs a privilege on Windows")
	}

	src := project(t)
	outside := filepath.Join(t.TempDir(), "outside")

	write(t, filepath.Dir(outside), map[string]string{"outside": "o"})

	links := map[string]string{
		"relative":  "a.go",
		"absolute":  filepath.Join(src, "testdata", "golden"),
		"escaping":  "../" + filepath.Base(src) + "-none",
		"elsewhere": outside,
	}

	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(src, name)); err != nil {
			t.Fatal(err)
		}
	}

	tree := copyOf(t, copyOf(t, src).Dir())

	for name, want := range map[string]string{
		"relative":  "a.go",
		"absolute":  filepath.Join("testdata", "golden"),
		"elsewhere": outside,
	} {
		got, err := os.Readlink(filepath.Join(tree.Dir(), name))
		if err != nil || got != want {
			t.Errorf("link %s leads to %q (%v), want %q", name, got, err, want)
		}
	}

	first := copyOf(t, src)

	got, err := os.Readlink(filepath.Join(first.Dir(), "escaping"))
	if want := filepath.Join(filepath.Dir(src), filepath.Base(src)+"-none"); err != nil || got != want {
		t.Errorf("a link out of the tree leads to %q (%v), want %q", got, err, want)
	}
}

// TestReset_LooksAtEveryDirectoryAndTheFilesInScope pins what a run of the
// tests of one package is checked for.
func TestReset_LooksAtEveryDirectoryAndTheFilesInScope(t *testing.T) {
	t.Parallel()

	tree := copyOf(t, project(t))
	outside := filepath.Join(tree.Dir(), "a.go")

	if err := os.WriteFile(outside, []byte("changed in place"), 0o600); err != nil {
		t.Fatal(err)
	}

	if dirty, err := tree.Reset("testdata"); err != nil || dirty {
		t.Errorf("a file out of scope written in place: %v, %v, want false, nil", dirty, err)
	}

	if err := os.WriteFile(filepath.Join(tree.Dir(), "new"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if dirty, err := tree.Reset("testdata"); err != nil || !dirty {
		t.Errorf("a file made out of scope: %v, %v, want true, nil", dirty, err)
	}

	if _, err := os.Lstat(filepath.Join(tree.Dir(), "new")); err == nil {
		t.Error("the file is still there")
	}
}
