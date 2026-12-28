package execution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/timing"
)

// namedCommand takes one branch under the name "go test" gives the binary of
// the package in tool.v3/v2 and another under any other name. Both return the
// sum, so the tests pass either way and only the name decides which they reach.
const namedCommand = `package main

import (
	"os"
	"path/filepath"
	"strings"
)

func Sum(a, b int) int {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "tool.v3.test" {
		return a + b // go test
	}

	return b + a // another name
}

func main() { println(Sum(5, 3)) }
`

// namedCommandTest makes a directory of a fixed name, so that the tests run in
// copies of the module and the overlay engine builds their binary itself.
const namedCommandTest = `package main

import (
	"os"
	"testing"
	"time"
)

func TestSum(t *testing.T) {
	if err := os.Mkdir("busy", 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove("busy")

	time.Sleep(200 * time.Millisecond)

	if got := Sum(5, 3); got != 8 {
		t.Fatalf("Sum(5, 3) = %d, want 8", got)
	}
}
`

func TestRunAll_TestBinaryHasTheNameGoTestGivesIt(t *testing.T) {
	t.Parallel()

	lineOf := func(marker string) int {
		before, _, _ := strings.Cut(namedCommand, marker)

		return strings.Count(before, "\n") + 1
	}
	reached, unreached := lineOf("// go test"), lineOf("// another name")

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()

			bc, mutants := module(t, map[string]string{
				"tool.v3/v2/a.go":      namedCommand,
				"tool.v3/v2/a_test.go": namedCommandTest,
			}, "tool.v3/v2/a.go")
			e := engineFor(t, bc, mode)

			phases := timing.New()
			e.SetTiming(phases)

			results, err := e.RunAll(context.Background(), mutants, 4, 60, nil)
			if err != nil {
				t.Fatal(err)
			}

			judged := map[int]int{}

			for _, r := range results {
				if r.Status == mutation.StatusNotViable || (r.Mutant.Line != reached && r.Mutant.Line != unreached) {
					continue
				}

				judged[r.Mutant.Line]++

				if killed := r.Status == mutation.StatusKilled; killed != (r.Mutant.Line == reached) {
					t.Errorf("line %d, %s: %s %s", r.Mutant.Line, r.Mutant.Description, r.Status, r.Error)
				}
			}

			if judged[reached] == 0 || judged[unreached] == 0 {
				t.Errorf("mutants judged per line: %v, want some on lines %d and %d", judged, reached, unreached)
			}

			// The overlay engine runs "go test" itself, which names the binary,
			// unless the tests run in copies of the module.
			var ran strings.Builder

			phases.Write(&ran, 4)

			if mode == ModeOverlay && !strings.Contains(ran.String(), "overlay mutant") {
				t.Errorf("no mutant ran in a binary the overlay engine built:\n%s", ran.String())
			}
		})
	}
}

func TestBuiltBinary_HasTheNameGoTestRunsItBy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, goos, built, want string
	}{
		{name: "no tests", goos: "linux"},
		{name: "unix", goos: "linux", built: "tool.test", want: "tool.test"},
		{name: "installer name outside windows", goos: "darwin", built: "update.test", want: "update.test"},
		{name: "windows", goos: "windows", built: "tool.test.exe", want: "tool.test.exe"},
		{name: "windows installer name", goos: "windows", built: "selfupdate.test.exe", want: "test.test.exe"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			built := filepath.Join(t.TempDir(), "built")

			if tt.built != "" {
				if err := os.Mkdir(built, 0o700); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(filepath.Join(built, tt.built), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			bin, err := builtBinary(built, tt.goos)
			if err != nil {
				t.Fatal(err)
			}

			if tt.want == "" {
				if bin != "" {
					t.Errorf("binary = %q, want none", bin)
				}

				return
			}

			if _, err := os.Stat(bin); err != nil || filepath.Base(bin) != tt.want {
				t.Errorf("binary = %q (%v), want a file named %q", bin, err, tt.want)
			}
		})
	}
}
