package gomu

import (
	"path/filepath"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

const (
	agentModule = "module example.com/agent\n\ngo 1.22\n"

	// Below has a boundary mutant ("<" to "<=") that the tests do not kill
	// until TestBelowEqual is added; Double is run by no test.
	agentSource = `package limit

// Below reports whether v is under max.
func Below(v, max int) bool {
	return v < max
}

// Double is not tested.
func Double(x int) int {
	return x * 2
}
`

	agentTest = `package limit

import "testing"

func TestBelow(t *testing.T) {
	if !Below(1, 3) {
		t.Fatal("Below(1, 3)")
	}

	if Below(5, 3) {
		t.Fatal("Below(5, 3)")
	}
}
`

	// agentBoundaryTest kills the boundary mutant of Below.
	agentBoundaryTest = `
func TestBelowEqual(t *testing.T) {
	if Below(3, 3) {
		t.Fatal("Below(3, 3)")
	}
}
`
)

// agentProject writes a one-package module and returns its root.
func agentProject(t *testing.T) string {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		"go.mod":              agentModule,
		"limit/limit.go":      agentSource,
		"limit/limit_test.go": agentTest,
	} {
		writeProjectFile(t, root, name, content)
	}

	return root
}

// storedEntries reads the result store of the module at root.
func storedEntries(t *testing.T, root string) []results.Entry {
	t.Helper()

	store, err := results.Open(filepath.Join(root, results.Dir, results.FileName))
	if err != nil {
		t.Fatal(err)
	}

	return store.Entries()
}

// entriesWithStatus returns the stored entries that have the given status.
func entriesWithStatus(entries []results.Entry, status mutation.Status) []results.Entry {
	var found []results.Entry

	for _, e := range entries {
		if e.Status == status {
			found = append(found, e)
		}
	}

	return found
}
