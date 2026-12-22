package gomu

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// patternProject writes a module of two packages with one mutant each and
// returns its directory, which the test works in.
func patternProject(t *testing.T) string {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	writeProjectFile(t, root, "go.mod", reuseModule)
	writeProjectFile(t, root, "lib/lib.go", libSource)
	writeProjectFile(t, root, "lib/sub/sub.go", strings.Replace(otherSource, "package other", "package sub", 1))
	writeProjectFile(t, root, "other/other.go", otherSource)
	t.Chdir(root)

	return root
}

// dryRunPaths runs a dry run of the patterns and returns its output.
func dryRunPaths(t *testing.T, opts RunOptions, patterns ...string) (string, error) {
	t.Helper()

	opts.DryRun = true

	engine, err := NewEngine(&opts)
	if err != nil {
		t.Fatal(err)
	}

	var runErr error

	out := captureStdout(t, func() {
		for _, p := range patterns {
			runErr = engine.Run(context.Background(), p, &opts)
		}
	})

	return out, runErr
}

func TestRun_GoPackagePatterns(t *testing.T) {
	patternProject(t)

	tests := []struct {
		pattern      string
		want, absent []string
	}{
		{"./...", []string{"lib/lib.go", "lib/sub/sub.go", "other/other.go"}, nil},
		{"./lib/...", []string{"lib/lib.go", "lib/sub/sub.go"}, []string{"other/other.go"}},
		{"./lib", []string{"lib/lib.go"}, []string{"lib/sub/sub.go", "other/other.go"}},
		{"example.com/proj/lib", []string{"lib/lib.go"}, []string{"lib/sub/sub.go"}},
		{"lib/lib.go", []string{"lib/lib.go"}, []string{"lib/sub/sub.go"}},
	}

	for _, tt := range tests {
		t.Run(tt.pattern, func(t *testing.T) {
			out, err := dryRunPaths(t, RunOptions{}, tt.pattern)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}

			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %s:\n%s", want, out)
				}
			}

			for _, absent := range tt.absent {
				if strings.Contains(out, absent) {
					t.Errorf("output has %s:\n%s", absent, out)
				}
			}
		})
	}
}
