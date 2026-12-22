package mutation

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var lineDirective = regexp.MustCompile(`/\*line :\d+:\d+\*/`)

// stmtLines returns the lines, as the compiler reports them, of the statements
// and functions of src that lie wholly before start or after end, keyed by
// kind and original offset.
func stmtLines(src []byte, start, end int) (map[string]int, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "input.go", src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}

	lines := map[string]int{}

	ast.Inspect(f, func(n ast.Node) bool {
		switch n.(type) {
		case ast.Stmt, *ast.FuncDecl:
			if _, empty := n.(*ast.EmptyStmt); empty {
				return true
			}

			off := fset.File(n.Pos()).Offset(n.Pos())
			if off >= end || fset.File(n.End()).Offset(n.End()) <= start {
				lines[fmt.Sprintf("%T", n)+"@"+fmt.Sprint(off)] = fset.Position(n.Pos()).Line
			}
		}

		return true
	})

	return lines, nil
}

// TestApplyMutantToSourceKeepingLines_MatchesTheFormattedMutant checks, for
// every mutant of every golden case, that the spliced source is the formatted
// mutant plus line directives.
func TestApplyMutantToSourceKeepingLines_MatchesTheFormattedMutant(t *testing.T) {
	t.Parallel()

	entries, err := fs.ReadDir(testdataFS, "testdata")
	if err != nil {
		t.Fatal(err)
	}

	checked := 0

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		path := filepath.Join("testdata", entry.Name(), "input.go")

		src, err := testdataFS.ReadFile(filepath.ToSlash(path))
		if err != nil {
			t.Fatal(err)
		}

		engine, err := New()
		if err != nil {
			t.Fatal(err)
		}

		mutants, err := engine.GenerateMutants(path)
		if err != nil {
			t.Fatal(err)
		}

		for _, m := range mutants {
			want, err := ApplyMutantToSource(src, "input.go", m)
			if err != nil {
				continue
			}

			got, err := ApplyMutantToSourceKeepingLines(src, "input.go", m)
			if err != nil {
				t.Errorf("%s: %s: %v", entry.Name(), m.Description, err)

				continue
			}

			checked++

			formatted, err := format.Source(lineDirective.ReplaceAll(got, nil))
			if err != nil {
				t.Errorf("%s: %s: the spliced source does not parse: %v\n%s", entry.Name(), m.Description, err, got)

				continue
			}

			if !bytes.Equal(withoutBlankLines(formatted), withoutBlankLines(normalize(t, want))) {
				t.Errorf("%s: %s: differs from the formatted mutant\nspliced:\n%s\nformatted:\n%s", entry.Name(), m.Description, got, want)
			}

			if bytes.Count(got, []byte("/*line")) > 1 {
				t.Errorf("%s: %s: more than one line directive", entry.Name(), m.Description)
			}

			// What the mutant does not touch stays on its line.
			before, err := stmtLines(src, m.StartOffset, m.EndOffset)
			if err != nil {
				t.Fatal(err)
			}

			after, err := stmtLines(got, 0, 0)
			if err != nil {
				t.Fatal(err)
			}

			if m.NodeType == "" {
				continue
			}

			for k, line := range before {
				// Offsets after the mutated code moved with the new text; the
				// kind and line are what is compared.
				kind, _, _ := strings.Cut(k, "@")
				found := false

				for k2, line2 := range after {
					if k2 != "" && strings.HasPrefix(k2, kind+"@") && line2 == line {
						found = true

						break
					}
				}

				if !found {
					t.Errorf("%s: %s: a %s on line %d moved:\n%s", entry.Name(), m.Description, kind, line, got)
				}
			}
		}
	}

	if checked < 50 {
		t.Errorf("only %d mutants were checked", checked)
	}
}

// normalize formats src again, as the printer leaves some spaces that gofmt
// does not.
func normalize(t *testing.T, src []byte) []byte {
	t.Helper()

	out, err := format.Source(src)
	if err != nil {
		t.Fatalf("the formatted mutant does not format: %v", err)
	}

	return out
}

// withoutBlankLines drops the empty lines, whose number the printer decides
// by the position of the node it prints.
func withoutBlankLines(src []byte) []byte {
	var out [][]byte

	for line := range bytes.SplitSeq(src, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) > 0 {
			out = append(out, line)
		}
	}

	return bytes.Join(out, []byte{'\n'})
}

const keepSrc = `package p

import "runtime"

func note(string) {}

func Line() int {
	_, _, l, _ := runtime.Caller(0)

	return l
}

func Target() int {
	note("a")
	note(
		"b",
	)

	if Line() > 0 {
		note("c")
	}

	x := 1
	x += 2

	return Line() + x
}
`

// TestApplyMutantToSourceKeepingLines_KeepsTheLinesAfterARemoval removes
// statements that span more or fewer lines than their replacement and checks
// that a call after them still sees the line it had.
func TestApplyMutantToSourceKeepingLines_KeepsTheLinesAfterARemoval(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "p.go")
	if err := os.WriteFile(path, []byte(keepSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	engine, err := New()
	if err != nil {
		t.Fatal(err)
	}

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatal(err)
	}

	before, _, _ := strings.Cut(keepSrc, "return Line() + x")
	wantLine := 1 + strings.Count(before, "\n")

	removals := 0

	for _, m := range mutants {
		switch m.Type {
		case expressionRemovalType, emptyBlockType, assignmentRemovalType, statementRemovalType:
		default:
			continue
		}

		removals++

		got, err := ApplyMutantToSourceKeepingLines([]byte(keepSrc), path, m)
		if err != nil {
			t.Fatalf("%s: %v", m.Description, err)
		}

		fset := token.NewFileSet()

		f, err := parser.ParseFile(fset, path, got, 0)
		if err != nil {
			t.Fatalf("%s: does not parse: %v\n%s", m.Description, err, got)
		}

		line := 0

		ast.Inspect(f, func(n ast.Node) bool {
			if ret, ok := n.(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
				if _, isBin := ret.Results[0].(*ast.BinaryExpr); isBin {
					line = fset.Position(ret.Pos()).Line
				}
			}

			return true
		})

		if line == 0 && m.Type == emptyBlockType {
			// The block that holds the return was emptied.
			continue
		}

		if line != wantLine {
			t.Errorf("%s: the last return is on line %d, want %d\n%s", m.Description, line, wantLine, got)
		}
	}

	// Target returns a value, so its whole body is not emptied.
	if removals < 4 {
		t.Errorf("only %d removals were checked", removals)
	}
}
