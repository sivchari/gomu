package analysis

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestInputHasher_EmbeddedFiles(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		"go.mod":        "module example.com/e\n\ngo 1.22\n",
		"e.go":          "package e\n\nimport _ \"embed\"\n\n//go:embed page.tmpl\nvar Page string\n",
		"e_test.go":     "package e\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed want.txt\nvar want string\n\nfunc TestPage(t *testing.T) { _ = want }\n",
		"page.tmpl":     "page",
		"want.txt":      "page",
		"not-used.tmpl": "page",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	h, err := NewInputHasher(root, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	want := []string{filepath.Join(root, "page.tmpl"), filepath.Join(root, "want.txt")}
	if got := h.EmbeddedFiles(); !slices.Equal(got, want) {
		t.Errorf("EmbeddedFiles() = %v, want %v", got, want)
	}
}
