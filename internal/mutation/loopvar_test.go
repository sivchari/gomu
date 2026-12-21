package mutation

import (
	"os"
	"path/filepath"
	"testing"
)

const loopSrc = `package p

func note(string) {}

func Target() []func() int {
	note("a")
	note(
		"b",
	)

	var fs []func() int

	for i := 0; i < 3; i++ {
		fs = append(fs, func() int { return i })
	}

	return fs
}
`

// TestApplyMutantToSourceKeepingLines_WritesNoDirectiveBeforeALoopOfOneVariable
// checks that the lines of the original are kept with a directive only where no
// loop that has one variable for all its iterations follows it, as a directive
// gives such a loop one for each with some compilers.
func TestApplyMutantToSourceKeepingLines_WritesNoDirectiveBeforeALoopOfOneVariable(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, goMod, src string
		directive        bool
	}{
		{"go1.12", "module p\n\ngo 1.12\n", loopSrc, false},
		{"go1.21", "module p\n\ngo 1.21\n", loopSrc, false},
		{"no directive", "module p\n", loopSrc, false},
		{"go1.22", "module p\n\ngo 1.22\n", loopSrc, true},
		{"go1.22 with a file of go1.21", "module p\n\ngo 1.22\n", "//go:build go1.21\n\n" + loopSrc, false},
		{"go1.12 with a file of go1.22", "module p\n\ngo 1.12\n", "//go:build go1.22\n\n" + loopSrc, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "p.go")

			for name, content := range map[string]string{"go.mod": tc.goMod, "p.go": tc.src} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			engine, err := New()
			if err != nil {
				t.Fatal(err)
			}

			mutants, err := engine.GenerateMutants(path)
			if err != nil {
				t.Fatal(err)
			}

			var removals, directives int

			for _, m := range mutants {
				if m.Type != statementRemovalType && m.Type != expressionRemovalType {
					continue
				}

				got, err := ApplyMutantToSourceKeepingLines([]byte(tc.src), path, m)
				if err != nil {
					t.Fatalf("%s: %v", m.Description, err)
				}

				removals++

				if lineDirective.Match(got) {
					directives++
				}
			}

			if removals == 0 {
				t.Fatal("no statement was removed")
			}

			if tc.directive && directives == 0 {
				t.Error("the lines after a removal are not put back")
			}

			if !tc.directive && directives != 0 {
				t.Errorf("%d removals write a line directive in front of a loop", directives)
			}
		})
	}
}
