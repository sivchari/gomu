//go:build unix

package execution

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// flagTest checks Add only where a flag of its own or its environment says so,
// and reads a file of the package directory, without which no run passes.
const flagTest = `package m

import (
	"flag"
	"os"
	"testing"
)

var strict = flag.Bool("strict", false, "check Add")

var mode = flag.String("mode", "", "strict checks Add")

func TestAdd(t *testing.T) {
	if _, err := os.ReadFile("testdata/file"); err != nil {
		t.Fatal(err)
	}

	checked := *strict || *mode == "strict" || os.Getenv("WRAPPED") == "1"

	if got := Add(1, 2); checked && got != 3 {
		wd, _ := os.Getwd()
		t.Fatal("ran in " + wd)
	}
}
`

// ranIn returns the directory that the failed test of flagTest says it ran in,
// with its symbolic links resolved.
func ranIn(output string) string {
	_, dir, _ := strings.Cut(output, "ran in ")
	// The line ends with a newline, or with an escaped one under -json.
	if end := strings.IndexAny(dir, "\n\\"); end >= 0 {
		dir = dir[:end]
	}

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return dir
	}

	return resolved
}

func TestRunAll_FlagsReachTheTestsAsGoTestGivesThem(t *testing.T) {
	t.Parallel()

	const src = "package m\n\nfunc Add(a, b int) int { return a + b }\n"

	tests := []struct {
		name   string
		args   []string
		want   mutation.Status
		output string
	}{
		{name: "no flag", want: mutation.StatusSurvived},
		{name: "a flag of the tests", args: []string{"-strict"}, want: mutation.StatusKilled},
		{name: "a flag of the tests with its value apart", args: []string{"-mode", "strict"}, want: mutation.StatusKilled},
		{name: "-exec runs the tests through a program", args: []string{"-exec=env WRAPPED=1"}, want: mutation.StatusKilled},
		{name: "-json", args: []string{"-json", "-strict"}, want: mutation.StatusKilled, output: `"Action":"fail"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			bc, mutants := module(t, map[string]string{
				"a.go":          src,
				"a_test.go":     flagTest,
				"testdata/file": "",
			}, "a.go")

			i := mutantAt(t, mutants, src, "func Add", "+", "-")
			e := engineFor(t, bc, ModeOverlay, tt.args...)

			results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			got := results[0]
			if got.Status != tt.want || !strings.Contains(got.Output, tt.output) {
				t.Errorf("status %s, want %s with %q in the output\n%s\n%s", got.Status, tt.want, tt.output, got.Error, got.Output)
			}

			// No test binary of its own can be asked whether these flags let
			// copies run, so the tests stay in the source directory.
			if tt.want == mutation.StatusKilled {
				source, err := filepath.EvalSymlinks(filepath.Dir(mutants[i].FilePath))
				if err != nil {
					t.Fatal(err)
				}

				if dir := ranIn(got.Output); dir != source {
					t.Errorf("the tests ran in %q, want the source directory %q", dir, source)
				}
			}
		})
	}
}

// TestRunAll_TestFlagsOfGOFLAGSReachEveryRun: "go test" applies them, so the
// original code, the recording, the mutants of both engines and the check of a
// package whose results are reused run under them. AddTest passes only with
// -short.
func TestRunAll_TestFlagsOfGOFLAGSReachEveryRun(t *testing.T) {
	tests := []struct {
		goflags string
		want    mutation.Status
		passes  bool
	}{
		{goflags: "", want: mutation.StatusError},
		{goflags: "-short", want: mutation.StatusKilled, passes: true},
		{goflags: "-short '-run=^TestNothing$'", want: mutation.StatusError, passes: true},
	}

	for _, tt := range tests {
		for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
			t.Run(string(mode)+" "+tt.goflags, func(t *testing.T) {
				// -count=1 also keeps an empty value from being taken for unset.
				t.Setenv("GOFLAGS", "-count=1 "+tt.goflags)

				bc, mutants := module(t, map[string]string{"a.go": addSrc, "a_test.go": addTest}, "a.go")
				i := mutantAt(t, mutants, addSrc, "func Add", "+", "-")
				e := engineFor(t, bc, mode)

				results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
				if err != nil {
					t.Fatal(err)
				}

				if got := results[0]; got.Status != tt.want {
					t.Errorf("status %s, want %s\n%s\n%s", got.Status, tt.want, got.Error, got.Output)
				}

				dir := filepath.Dir(mutants[i].FilePath)

				e.ForgetPackages()

				if err := e.CheckPackages(context.Background(), []string{dir}, 1, 60); err != nil {
					t.Fatal(err)
				}

				if failure := e.Failure(dir); (failure == nil) != tt.passes {
					t.Errorf("failure of the check = %+v, want passing %t", failure, tt.passes)
				}
			})
		}
	}
}

func TestRunAll_VetFlagChecksTheMutants(t *testing.T) {
	t.Parallel()

	const src = `package m

import "fmt"

func Show(n int) string { return fmt.Sprintf("%d", n) }
`

	tests := []struct {
		name   string
		args   []string
		want   mutation.Status
		output string
	}{
		{name: "vet is off unless asked for", want: mutation.StatusKilled},
		{name: "-vet", args: []string{"-vet=printf"}, want: mutation.StatusError, output: "formatting directive"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			bc, mutants := module(t, map[string]string{
				"a.go": src,
				"a_test.go": `package m

import "testing"

func TestShow(t *testing.T) {
	if got := Show(1); got != "1" {
		t.Fatal(got)
	}
}
`,
			}, "a.go")

			i := mutantAt(t, mutants, src, "func Show", `"%d"`, `""`)
			e := engineFor(t, bc, ModeOverlay, tt.args...)

			results, err := e.RunAll(context.Background(), mutants[i:i+1], 1, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			got := results[0]
			if got.Status != tt.want || !strings.Contains(got.Output, tt.output) {
				t.Errorf("status %s, want %s with %q in the output\n%s\n%s", got.Status, tt.want, tt.output, got.Error, got.Output)
			}
		})
	}
}
