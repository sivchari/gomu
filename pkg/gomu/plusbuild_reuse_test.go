package gomu

import (
	"path/filepath"
	"testing"
)

// TestRun_ReuseFollowsFunctionsBesideAPlusBuildFile checks reuse across edits
// in a module with a // +build-only file, which is built separately.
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
		"idle.go": "package m\n\nfunc Idle(a int) int {\n\treturn a + 1\n}\n",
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
		file, old, new, changed string
	}{
		"the constrained file": {"diff.go", "return a - b", "return a - b + 0", "Diff"},
		"a file beside it":     {"neg.go", "return 0 - a", "return 0 - a + 0", "Neg"},
	} {
		t.Run(name, func(t *testing.T) {
			project := copyProject(t, base)

			editFile(t, project, tc.file, tc.old, tc.new)

			requireRerun(t, planProject(t, project), []string{tc.changed, "Sum", "Idle"}, nil)
		})
	}
}
