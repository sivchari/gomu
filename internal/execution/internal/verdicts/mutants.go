package verdicts

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// Module writes files as a module in a temporary directory and returns its
// build context and the mutants of the files named mutate.
func Module(t *testing.T, files map[string]string, mutate ...string) (*analysis.BuildContext, []mutation.Mutant) {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	dir := t.TempDir()

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	files["go.mod"] = "module example.com/m\n\ngo 1.22\n"

	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	bc, err := analysis.LoadBuildContext(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	gen, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	gen.SetBuildContext(bc)

	var mutants []mutation.Mutant

	for _, name := range mutate {
		generated, err := gen.GenerateMutants(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}

		mutants = append(mutants, generated...)
	}

	return bc, mutants
}

// NewProject writes files into a fresh directory, whose symlinks are resolved
// the way the go tool reports paths, and returns it.
func NewProject(t *testing.T, files map[string]string) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range files {
		path := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// MutantsOf generates the mutants of one file only, as a .gomuignore that
// lets a single file through does.
func MutantsOf(t *testing.T, bc *analysis.BuildContext, path string) []mutation.Mutant {
	t.Helper()

	gen, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	gen.SetBuildContext(bc)

	mutants, err := gen.GenerateMutants(path)
	if err != nil {
		t.Fatalf("GenerateMutants(%s): %v", path, err)
	}

	return mutants
}

// copyTree copies the fixture module src into a fresh temporary directory and
// returns it with symlinks resolved, so paths match what the go tool reports.
func copyTree(t *testing.T, src string) string {
	t.Helper()

	dst := t.TempDir()

	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(src, path)
		if err != nil {
			return fmt.Errorf("rel %s: %w", path, err)
		}

		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}

		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		t.Fatalf("copy %s: %v", src, err)
	}

	resolved, err := filepath.EvalSymlinks(dst)
	if err != nil {
		t.Fatal(err)
	}

	return resolved
}

// fixtureMutants generates the mutants of every production file under dir.
func fixtureMutants(t *testing.T, dir string, bc *analysis.BuildContext) []mutation.Mutant {
	t.Helper()

	gen, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	gen.SetBuildContext(bc)

	var files []string

	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	sort.Strings(files)

	var mutants []mutation.Mutant

	for _, file := range files {
		generated, err := gen.GenerateMutants(file)
		if err != nil {
			t.Fatalf("GenerateMutants(%s): %v", file, err)
		}

		mutants = append(mutants, generated...)
	}

	return mutants
}

// SwitchedTypes are the kinds of mutant that can be switched at run time.
var SwitchedTypes = []string{
	"arithmetic_binary", "arithmetic_assign", "arithmetic_incdec", "bitwise_binary",
	"conditional_binary", "logical_binary", "logical_not_removal", "invert_negatives",
	"remove_self_assignments", "branch_condition", "loop_condition", "break_continue", "error_nilify",
	"empty_block", "statement_removal", "expression_removal", "assignment_removal",
	"switch_case_body_removal", "string_literal", "boundary_value", "return_zero_value", "return_bool_literal",
}

// thinOut keeps every mutant of the kinds that can be switched at run time,
// except that only every third mutant that shifts an integer literal is kept:
// there are many, and each is also built on its own to compare. Of the other
// kinds, the first keep are kept.
func thinOut(mutants []mutation.Mutant, keep int) []mutation.Mutant {
	var (
		out        []mutation.Mutant
		boundaries int
	)

	for _, m := range mutants {
		switch {
		case m.Type == "boundary_value":
			if boundaries%3 == 0 {
				out = append(out, m)
			}

			boundaries++
		case slices.Contains(SwitchedTypes, m.Type):
			out = append(out, m)
		case keep > 0:
			out = append(out, m)
			keep--
		}
	}

	return out
}

// WithoutSharedState drops the mutants of Set and Get, which only a test that
// runs after TestSet can tell from the original; they are the subject of
// TestRunAll_ReportsCoverageAndJudgesReachedMutants.
func WithoutSharedState(mutants []mutation.Mutant) []mutation.Mutant {
	var lines []int

	for i, l := range strings.Split(SelectionSrc, "\n") {
		if strings.HasPrefix(l, "func Set(") || strings.HasPrefix(l, "func Get(") {
			lines = append(lines, i+1)
		}
	}

	return slices.DeleteFunc(slices.Clone(mutants), func(m mutation.Mutant) bool { return slices.Contains(lines, m.Line) })
}

// Part is the part of testdata/diff that one test compares: some of its
// packages, several so that one run still has more than one package to build,
// and what must come out of them.
type Part struct {
	Packages []string
	// Types are the kinds that must have a mutant switched at run time.
	Types []string
	// FallsBack is set where some mutants must be built on their own.
	FallsBack bool
}

// Parts divide testdata/diff. Each is compared by a test of its own, so
// that gomu selects and fails them one by one; TestSchemata_OverlayPartsCoverTheFixture
// checks that together they leave nothing out.
var Parts = map[string]Part{
	"statements": {
		Packages: []string{"app", "stmts", "stmtsinit"},
		Types: []string{
			"arithmetic_assign", "arithmetic_binary", "arithmetic_incdec", "assignment_removal",
			"boundary_value", "branch_condition", "conditional_binary", "empty_block",
			"expression_removal", "invert_negatives", "loop_condition", "remove_self_assignments",
			"return_bool_literal", "return_zero_value", "statement_removal", "string_literal",
			"switch_case_body_removal",
		},
		FallsBack: true,
	},
	"operators": {
		Packages: []string{"calc", "gen", "notest"},
		Types: []string{
			"arithmetic_assign", "arithmetic_binary", "arithmetic_incdec", "assignment_removal",
			"bitwise_binary", "boundary_value", "branch_condition", "break_continue",
			"conditional_binary", "empty_block", "invert_negatives", "logical_binary",
			"loop_condition", "remove_self_assignments", "statement_removal", "string_literal",
		},
		FallsBack: true,
	},
	"loops": {
		Packages: []string{"loops", "multi"},
		Types: []string{
			"arithmetic_assign", "arithmetic_binary", "arithmetic_incdec", "assignment_removal",
			"boundary_value", "branch_condition", "break_continue", "conditional_binary",
			"empty_block", "expression_removal", "loop_condition", "remove_self_assignments",
			"statement_removal",
		},
	},
	"conditions": {
		Packages: []string{"cases", "consts", "logic"},
		Types: []string{
			"arithmetic_assign", "arithmetic_binary", "arithmetic_incdec", "assignment_removal",
			"bitwise_binary", "boundary_value", "branch_condition", "break_continue",
			"conditional_binary", "empty_block", "error_nilify", "invert_negatives",
			"logical_binary", "logical_not_removal", "loop_condition", "remove_self_assignments",
			"return_bool_literal", "return_zero_value", "statement_removal", "string_literal",
			"switch_case_body_removal",
		},
		FallsBack: true,
	},
}
