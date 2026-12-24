package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// temporary is a tree with what a running test makes and removes again.
func temporary(t *testing.T) string {
	t.Helper()

	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "tmp"), 0o750); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"a.go", "tmp/main.go", "z.go"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return src
}

func TestCopy_SourceThatLosesAnEntryMeanwhileIsReportedAsChanged(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		// gone is removed when the walk reaches when, before or after what
		// that entry is has been read.
		when, gone string
		stated     bool
	}{
		"a file before it is looked at":           {when: "a.go", gone: "a.go"},
		"a file before it is copied":              {when: "a.go", gone: "a.go", stated: true},
		"a directory before it is looked at":      {when: "tmp", gone: "tmp"},
		"a directory before its files are listed": {when: "tmp", gone: "tmp", stated: true},
		"a file after it is copied":               {when: "z.go", gone: "a.go"},
		"a directory after it is copied":          {when: "z.go", gone: "tmp"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, err := filepath.EvalSymlinks(temporary(t))
			if err != nil {
				t.Fatal(err)
			}

			_, err = copyTree(src, filepath.Join(t.TempDir(), "copy"), "", func(path string, stated bool) {
				if path == filepath.Join(src, tt.when) && stated == tt.stated {
					if err := os.RemoveAll(filepath.Join(src, tt.gone)); err != nil {
						t.Error(err)
					}
				}
			})
			if !errors.Is(err, ErrChanged) {
				t.Errorf("copy = %v, want ErrChanged", err)
			}
		})
	}
}

func TestCopy_WhatCannotBeReadIsNoChangeOfTheSource(t *testing.T) {
	t.Parallel()

	src := temporary(t)
	locked := filepath.Join(src, "tmp")

	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(locked, 0o750) }) //nolint:gosec // It goes with the test.

	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("the directory can be read all the same, as on Windows or as root")
	}

	_, err := Copy(src, filepath.Join(t.TempDir(), "copy"), "")
	if !errors.Is(err, os.ErrPermission) || errors.Is(err, ErrChanged) {
		t.Errorf("Copy() = %v, want a permission error", err)
	}
}

func TestTake_FileThatGoesWhileItIsListedIsNotInTheSnapshot(t *testing.T) {
	t.Parallel()

	src, err := filepath.EvalSymlinks(temporary(t))
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := takeTree(src, "", func(path string) {
		if filepath.Base(path) == "a.go" {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
		}
	})
	if err != nil {
		t.Fatalf("Take() = %v", err)
	}

	if changed, err := snapshot.Changed(); err != nil || changed != "" {
		t.Errorf("Changed() = %q, %v, want none", changed, err)
	}
}
