package mutation

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"reflect"
)

// ApplyMutantToSourceKeepingLines returns src with mutant applied, changing
// only the text of the smallest piece of the file that the mutant changes.
//
// Everything else is the original, byte for byte, unlike ApplyMutantToSource,
// which prints the whole file again and so moves the lines after a removed
// statement. Where the new text has another number of lines than the text it
// replaces, a line directive tells the compiler where the original continues,
// so that panics and test failures report the lines of the original file.
// Where a loop that has one variable for all its iterations follows, there is
// none, as it would give the loop one for each (see loopFollows).
func ApplyMutantToSourceKeepingLines(src []byte, filename string, mutant Mutant) ([]byte, error) {
	s, err := NewSource(filename, src)
	if err != nil {
		return nil, err
	}

	return s.Apply(mutant)
}

// Source is a file that mutants are applied to, parsed once for all of them. It
// is safe for concurrent use.
type Source struct {
	filename string
	src      []byte
	fset     *token.FileSet
	file     *ast.File
}

// NewSource parses src, the content of the file filename. src must not be
// changed while the Source is in use.
func NewSource(filename string, src []byte) (*Source, error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("failed to parse file: %w", err)
	}

	return &Source{filename: filename, src: src, fset: fset, file: file}, nil
}

// Holds reports whether s was made of src as the content of filename.
func (s *Source) Holds(filename string, src []byte) bool {
	return s.filename == filename && bytes.Equal(s.src, src)
}

// Apply is ApplyMutantToSourceKeepingLines of the file of s. The work a mutant
// takes grows with its top-level declaration and not with the file.
func (s *Source) Apply(mutant Mutant) ([]byte, error) {
	tokFile := s.fset.File(s.file.FileStart)

	// The mutant is applied to a copy of the declaration that holds it, parsed as
	// a file of its own, or of the whole file where it is in none. first is the
	// number of nodes the copy has before those of root.
	var root ast.Node = s.file

	text, first, inCopy := s.src, 0, mutant

	if d := s.declOf(mutant); d != nil {
		start, end := tokFile.Offset(d.Pos()), tokFile.Offset(d.End())
		root, first, text = d, 1, append([]byte(declClause), s.src[start:end]...)
		inCopy.StartOffset += len(declClause) - start
		inCopy.EndOffset += len(declClause) - start
	}

	workSet := token.NewFileSet()

	work, err := parser.ParseFile(workSet, s.filename, text, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("failed to parse file: %w", err)
	}

	at, ok := applyToFile(workSet, work, inCopy)
	if !ok {
		return nil, noTargetError(s.filename, mutant)
	}

	was, now := nodeAt(root, at.index-first), at.target
	if at.replacement != nil {
		now = at.replacement
	}

	lost := fmt.Errorf("failed to locate the mutated code at %s:%d:%d", s.filename, mutant.Line, mutant.Column)
	if was == nil || now == nil {
		return nil, lost
	}

	was, now = smallestChange(was, now)
	if was == nil {
		return bytes.Clone(s.src), nil
	}

	start, end, ok := byteSpan(tokFile, was)
	if !ok {
		return nil, lost
	}

	var printed bytes.Buffer

	cfg := printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 8}
	if err := cfg.Fprint(&printed, workSet, now); err != nil {
		return nil, fmt.Errorf("failed to write mutated code: %w", err)
	}

	if needsParens(root, was, now) {
		printed = *bytes.NewBufferString("(" + printed.String() + ")")
	}

	out := make([]byte, 0, len(s.src)+printed.Len())
	out = append(out, s.src[:start]...)
	out = append(out, printed.Bytes()...)

	if bytes.Count(printed.Bytes(), []byte{'\n'}) != bytes.Count(s.src[start:end], []byte{'\n'}) &&
		!loopFollows(s.filename, s.file, tokFile, end) {
		pos := s.fset.PositionFor(s.file.FileStart+token.Pos(end), false)
		out = fmt.Appendf(out, "/*line :%d:%d*/", pos.Line, pos.Column)
	}

	return append(out, s.src[end:]...), nil
}

// declOf returns the top-level declaration that holds mutant, or nil.
func (s *Source) declOf(mutant Mutant) ast.Decl {
	// A mutant located by line and column alone is looked for in the whole file.
	if mutant.NodeType == "" {
		return nil
	}

	tokFile := s.fset.File(s.file.FileStart)

	for _, d := range s.file.Decls {
		start, end, ok := byteSpan(tokFile, d)
		if ok && start <= mutant.StartOffset && mutant.EndOffset <= end {
			return d
		}
	}

	return nil
}

// smallestChange returns the innermost pair of nodes, one of each tree, that
// contains everything that differs between the trees a and b, which have the
// same shape except for the change, or nil if they are the same.
func smallestChange(a, b ast.Node) (ast.Node, ast.Node) {
	if !sameShallow(a, b) {
		return a, b
	}

	ca, cb := childrenOf(a), childrenOf(b)

	if len(ca) != len(cb) {
		return a, b
	}

	changed := -1

	for i := range ca {
		if x, _ := smallestChange(ca[i], cb[i]); x == nil {
			continue
		}

		if changed >= 0 {
			// Two children differ: this is the smallest node with all changes.
			return a, b
		}

		changed = i
	}

	if changed < 0 {
		return nil, nil
	}

	return smallestChange(ca[changed], cb[changed])
}

// sameShallow reports whether a and b are nodes of one type whose own fields,
// the ones that are not other nodes or positions, are equal.
func sameShallow(a, b ast.Node) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}

	va, vb = va.Elem(), vb.Elem()

	for i := range va.NumField() {
		f := va.Type().Field(i)

		switch f.Type.Kind() {
		case reflect.String, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		default:
			continue
		}

		if f.Type == reflect.TypeFor[token.Pos]() {
			continue
		}

		if !reflect.DeepEqual(va.Field(i).Interface(), vb.Field(i).Interface()) {
			return false
		}
	}

	return true
}

// childrenOf returns the nodes directly inside n, in the order ast.Walk visits
// them. Comments are not nodes of the tree it walks.
func childrenOf(n ast.Node) []ast.Node {
	var out []ast.Node

	ast.Inspect(n, func(c ast.Node) bool {
		if c == n {
			return true
		}

		if c != nil {
			out = append(out, c)
		}

		return false
	})

	return out
}

// needsParens reports whether the binary expression now, which takes the place
// of was, has to be written in parentheses to stay one operand of the binary
// expression that holds was: its operator binds less tightly than the context
// expects. go/printer decides the same when it writes a whole tree.
func needsParens(root, was, now ast.Node) bool {
	bin, ok := now.(*ast.BinaryExpr)
	if !ok {
		return false
	}

	var parent *ast.BinaryExpr

	ast.Inspect(root, func(n ast.Node) bool {
		if p, ok := n.(*ast.BinaryExpr); ok && (ast.Node(p.X) == was || ast.Node(p.Y) == was) {
			parent = p
		}

		return parent == nil
	})

	if parent == nil {
		return false
	}

	if ast.Node(parent.X) == was {
		return bin.Op.Precedence() < parent.Op.Precedence()
	}

	return bin.Op.Precedence() <= parent.Op.Precedence()
}
