package execution

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestMeasureMemory_RaisesTheBoundUntilTheOriginalPasses(t *testing.T) {
	tests := []struct {
		name string
		// needs is what the tests of the package hold.
		needs  int64
		bounds []int64
		want   int64
	}{
		{"a small package", 10 << 20, []int64{256 << 20}, 1 << 30},
		{"a large package", 700 << 20, []int64{256 << 20, 1 << 30}, 4 << 30},
		{"a huge package", 9 << 30, []int64{256 << 20, 1 << 30, 4 << 30, 16 << 30}, 64 << 30},
		{"more than any bound", 1 << 40, []int64{256 << 20, 1 << 30, 4 << 30, 16 << 30, 0}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &Engine{warn: os.Stderr}

			var bounds []int64

			e.measureMemory("dir", func(bound int64) mutation.Result {
				bounds = append(bounds, bound)
				if bound > 0 && bound < tt.needs {
					return mutation.Result{Status: mutation.StatusTimedOut, Error: ErrorMemoryLimit}
				}

				return mutation.Result{Status: mutation.StatusSurvived}
			})

			if !slices.Equal(bounds, tt.bounds) {
				t.Errorf("tried %v, want %v", bounds, tt.bounds)
			}

			if got := e.memoryBound("dir"); got != tt.want {
				t.Errorf("bound = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestPackageName(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"gen.go": "//go:build ignore\n\npackage main\n",
		"a.go":   "package a\n",
	})

	// A file the build leaves out does not name the package.
	if got := packageName(dir, filepath.Join(dir, "gen.go")); got != "a" {
		t.Errorf("packageName = %q, want a", got)
	}
}
