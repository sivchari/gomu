package mutation

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sivchari/gomu/internal/analysis"
)

// idLength is the number of hex characters of a mutant's ID.
const idLength = 12

// SetRoot sets the module root that the IDs of mutants are relative to. Without
// it the root is the nearest directory above the file that holds a go.mod.
func (e *Engine) SetRoot(root string) {
	e.root = root
}

// moduleRelative returns path relative to the module root, with slashes, so
// that an ID does not depend on where the module is checked out. A file that
// is under no module is named by its base name.
func (e *Engine) moduleRelative(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.ToSlash(filepath.Base(path))
	}

	root := e.root
	if root == "" {
		root = analysis.FindModuleRoot(filepath.Dir(abs))
	}

	if root != "" {
		if rel, err := filepath.Rel(root, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}

	return filepath.ToSlash(filepath.Base(abs))
}

// funcSpan is the byte range of a top-level function or method of a file.
type funcSpan struct {
	name       string
	start, end int
}

// functionSpans returns the functions declared in file, named the way a mutant
// names its enclosing function: "Name" for a function and "Recv.Name" for a
// method, without the pointer or the type parameters of the receiver.
func functionSpans(fset *token.FileSet, file *ast.File) []funcSpan {
	spans := make([]funcSpan, 0, len(file.Decls))

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}

		name := fn.Name.Name

		if fn.Recv != nil && len(fn.Recv.List) == 1 {
			if recv := receiverName(fn.Recv.List[0].Type); recv != "" {
				name = recv + "." + name
			}
		}

		start, end, ok := byteSpan(fset.File(fn.Pos()), fn)
		if !ok {
			continue
		}

		spans = append(spans, funcSpan{name: name, start: start, end: end})
	}

	return spans
}

// receiverName returns the type name of a method receiver, without pointers,
// parentheses or type arguments.
func receiverName(expr ast.Expr) string {
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.ParenExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// enclosingFunction returns the name of the function that holds m, or "" for
// code outside any function (a package-level variable, for example).
func enclosingFunction(spans []funcSpan, m Mutant) string {
	if m.NodeType == "" {
		return ""
	}

	for _, s := range spans {
		if m.StartOffset >= s.start && m.EndOffset <= s.end {
			return s.name
		}
	}

	return ""
}

// idKey is what two mutants must share to be told apart only by their order.
type idKey struct {
	function, typ, original, mutated string
}

// assignIDs sets the Function and ID of every mutant of the file at rel.
//
// An ID is derived from the file, the function that holds the mutant, what is
// changed into what, and how many mutants of the same change precede it in that
// function. It contains no line or column: code added or removed elsewhere
// leaves it alone, and only a change to the mutated code itself, or to the
// number of identical mutations in its function, changes it.
func assignIDs(rel string, spans []funcSpan, mutants []Mutant) {
	seen := make(map[idKey]int, len(mutants))

	for i := range mutants {
		m := &mutants[i]
		m.Function = enclosingFunction(spans, *m)

		key := idKey{m.Function, m.Type, m.Original, m.Mutated}
		n := seen[key]
		seen[key] = n + 1

		m.ID = stableID(rel, key, n)
	}
}

// stableID hashes the parts of an ID into idLength hex characters.
func stableID(rel string, key idKey, occurrence int) string {
	h := sha256.New()

	for _, part := range []string{rel, key.function, key.typ, key.original, key.mutated, strconv.Itoa(occurrence)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil))[:idLength]
}
