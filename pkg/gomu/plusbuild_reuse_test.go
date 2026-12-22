package gomu

import (
	"path/filepath"
	"testing"
)

// TestRun_ReuseFollowsFunctionsBesideAPlusBuildFile checks that a file that
// has only a // +build constraint, in a module that predates generics, leaves
// results reused per function: an edit of a function in it, or of one beside
// it, reruns the mutants of that function and keeps those of a function no
// test of which enters it. The mutants of the constrained file are built on
// their own, which every test judges.
func TestRun_ReuseFollowsFunctionsBesideAPlusBuildFile(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		"go.mod":  "module example.com/m\n",
		"sum.go":  "package m\n\nfunc Sum(a, b int) int {\n\treturn a + b\n}\n",
		"neg.go":  "package m\n\nfunc Neg(a int) int {\n\treturn 0 - a\n}\n",
		"diff.go": "// +build !ignore_me\n\npackage m\n\nfunc Diff(a, b int) int {\n\treturn a - b\n}\n",
		"m_test.go": "package m\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\tif Sum(1, 2) != 3 {\n\t\tt.Fatal(\"sum\")\n\t}\n}\n\n" +
			"func TestNeg(t *testing.T) {\n\tif Neg(2) != -2 {\n\t\tt.Fatal(\"neg\")\n\t}\n}\n\n" +
			"func TestDiff(t *testing.T) {\n\tif Diff(3, 2) != 1 {\n\t\tt.Fatal(\"diff\")\n\t}\n}\n",
	} {
		writeProjectFile(t, base, name, content)
	}

	requireOK(t, runProject(t, base, &RunOptions{}))

	for name, tc := range map[string]struct {
		file, old, new, again, kept string
	}{
		"the constrained file": {"diff.go", "return a - b", "return a - b + 0", "Diff", "Sum"},
		"a file beside it":     {"neg.go", "return 0 - a", "return 0 - a + 0", "Neg", "Sum"},
	} {
		t.Run(name, func(t *testing.T) {
			project := copyProject(t, base)

			editFile(t, project, tc.file, tc.old, tc.new)

			requireRerun(t, runProject(t, project, &RunOptions{}), []string{tc.again}, []string{tc.kept})
		})
	}
}
