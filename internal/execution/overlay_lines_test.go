package execution

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

const linesSrc = `package p

func note(...string) {}

func Last() int {
	note("a")
	note(
		"b",
	)

	x := 1
	x += 2

	return x
}
`

// TestOverlayMutatedSource_KeepsTheLinesOfTheFile checks that the source the
// overlay engine builds has every statement it did not touch where the
// original had it, whatever the mutant removes.
func TestOverlayMutatedSource_KeepsTheLinesOfTheFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "p.go")

	if err := os.WriteFile(path, []byte(linesSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	engine, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatal(err)
	}

	overlay, err := NewOverlayMutator()
	if err != nil {
		t.Fatal(err)
	}
	defer overlay.Cleanup()

	before, _, _ := strings.Cut(linesSrc, "return x")
	want := 1 + strings.Count(before, "\n")

	removals := 0

	for _, m := range mutants {
		if m.Type != "expression_removal" && m.Type != "assignment_removal" {
			continue
		}

		removals++

		_, mutated, err := overlay.MutatedSource(m)
		if err != nil {
			t.Fatalf("%s: %v", m.Description, err)
		}

		fset := token.NewFileSet()

		f, err := parser.ParseFile(fset, path, mutated, 0)
		if err != nil {
			t.Fatalf("%s: %v\n%s", m.Description, err, mutated)
		}

		got := 0

		ast.Inspect(f, func(n ast.Node) bool {
			if ret, ok := n.(*ast.ReturnStmt); ok {
				got = fset.Position(ret.Pos()).Line
			}

			return true
		})

		if got != want {
			t.Errorf("%s: return is on line %d, want %d\n%s", m.Description, got, want, mutated)
		}
	}

	if removals < 3 {
		t.Errorf("%d removals were checked", removals)
	}
}
