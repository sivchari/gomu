package execution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

// suite is what the tests of a package do to files: cwd is the directory they
// run in, and src the one of the package in the source, which they would find
// with runtime.Caller. inSource is set for the run in the source directory.
type suite func(t *testing.T, cwd, src string, inSource bool)

// write writes content to path, adding to it what was there when grow is set,
// so that no two writes leave the same size.
func write(t *testing.T, path, content string, grow bool) {
	t.Helper()

	if grow {
		before, _ := os.ReadFile(path)
		content += string(before)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Error(err)
	}
}

func absent(path string) bool {
	_, err := os.Stat(path)

	return os.IsNotExist(err)
}

// sourceModule writes a module with a package p that holds a data file written
// long ago, and returns the directory of p.
func sourceModule(t *testing.T) string {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "p")

	for _, d := range []string{dir, filepath.Join(root, "q")} {
		if err := os.Mkdir(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	write(t, filepath.Join(root, "go.mod"), "module example.com/m\n\ngo 1.22\n", false)
	write(t, filepath.Join(dir, "a.go"), "package p\n", false)
	write(t, filepath.Join(dir, "data"), "data", false)

	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "data"), past, past); err != nil {
		t.Fatal(err)
	}

	return dir
}

func TestProbe_OneAtATimeOnlyWhereRunsInCopiesWriteToTheSource(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		tests  suite
		serial bool
	}{
		"writes nothing": {tests: func(*testing.T, string, string, bool) {}},
		"writes a file relative to its directory": {tests: func(t *testing.T, cwd, _ string, _ bool) {
			write(t, filepath.Join(cwd, "out"), "x", true)
		}},
		"rewrites a file of the module as it was": {tests: func(t *testing.T, cwd, _ string, _ bool) {
			write(t, filepath.Join(cwd, "data"), "data", false)
		}},
		"makes a file where there is none": {tests: func(t *testing.T, cwd, _ string, _ bool) {
			if path := filepath.Join(cwd, "out"); absent(path) {
				write(t, path, "x", false)
			}
		}},
		"removes a file of the module": {tests: func(_ *testing.T, cwd, _ string, _ bool) {
			_ = os.Remove(filepath.Join(cwd, "data"))
		}},
		"writes by full path": {serial: true, tests: func(t *testing.T, _, src string, _ bool) {
			write(t, filepath.Join(src, "out"), "x", true)
		}},
		"rewrites a file by full path as it was": {serial: true, tests: func(t *testing.T, _, src string, _ bool) {
			write(t, filepath.Join(src, "data"), "data", false)
		}},
		"makes a file by full path where there is none": {serial: true, tests: func(t *testing.T, _, src string, _ bool) {
			if path := filepath.Join(src, "out"); absent(path) {
				write(t, path, "x", false)
			}
		}},
		"removes a file by full path": {serial: true, tests: func(_ *testing.T, _, src string, _ bool) {
			_ = os.Remove(filepath.Join(src, "data"))
		}},
		"writes one file both relatively and by full path": {serial: true, tests: func(t *testing.T, cwd, src string, _ bool) {
			write(t, filepath.Join(cwd, "out"), "x", true)
			write(t, filepath.Join(src, "out"), "y", true)
		}},
		// Nothing says who wrote these, so they count against the package.
		"writes outside its directory": {serial: true, tests: func(t *testing.T, cwd, _ string, _ bool) {
			write(t, filepath.Join(cwd, "..", "q", "out"), "x", true)
		}},
		"runs while another package writes": {serial: true, tests: func(t *testing.T, cwd, src string, inSource bool) {
			write(t, filepath.Join(cwd, "out"), "x", true)

			if inSource {
				write(t, filepath.Join(src, "..", "q", "out"), "x", true)
			}
		}},
	}

	for name, tt := range tests {
		for _, workers := range []int{1, 4} {
			t.Run(name+map[int]string{1: " with one worker", 4: ""}[workers], func(t *testing.T) {
				t.Parallel()

				dir := sourceModule(t)

				e, err := New()
				if err != nil {
					t.Fatal(err)
				}

				t.Cleanup(func() { _ = e.Close() })

				var warnings strings.Builder

				e.SetWarnWriter(&warnings)

				// The writes of runs that are made at once are not to tear each
				// other: what is looked at is which files they reach.
				var mu sync.Mutex

				run := func(cwd string, inSource bool) mutation.Result {
					mu.Lock()
					defer mu.Unlock()

					tt.tests(t, cwd, dir, inSource)

					return mutation.Result{Status: mutation.StatusSurvived}
				}

				e.probe(context.Background(), dir, workers,
					func() mutation.Result { return run(dir, true) },
					func(cwd string) mutation.Result { return run(cwd, false) })

				s := e.isolationOf(dir)
				if s == nil || s.pool == nil {
					t.Fatalf("the tests do not run in copies: %q", warnings.String())
				}

				if serial := s.slots != nil; serial != tt.serial {
					t.Errorf("one at a time = %v, want %v: %q", serial, tt.serial, warnings.String())
				}
			})
		}
	}
}

// TestRunAll_TestsThatWriteByRelativePathRunAtOnce writes a file in the
// directory the tests run in, which each copy holds for itself.
func TestRunAll_TestsThatWriteByRelativePathRunAtOnce(t *testing.T) {
	t.Parallel()

	test := `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	os.WriteFile("report.json", []byte("{}"), 0o600)
	if Add(1, 2) != 3 {
		t.Fatal("wrong")
	}
}
`

	_, warnings := runIsolated(t, ModeSchemata, map[string]string{"a.go": survivor, "a_test.go": test})

	if strings.Contains(warnings, "Note:") {
		t.Errorf("warnings: %s", warnings)
	}
}
