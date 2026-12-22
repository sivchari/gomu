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
	pristineSet := token.NewFileSet()

	pristine, err := parser.ParseFile(pristineSet, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("failed to parse file: %w", err)
	}

	workSet := token.NewFileSet()

	work, err := parser.ParseFile(workSet, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("failed to parse file: %w", err)
	}

	at, ok := applyToFile(workSet, work, mutant)
	if !ok {
		return nil, noTargetError(filename, mutant)
	}

	was, now := nodeAt(pristine, at.index), at.target
	if at.replacement != nil {
		now = at.replacement
	}

	if was == nil || now == nil {
		return nil, fmt.Errorf("failed to locate the mutated code at %s:%d:%d", filename, mutant.Line, mutant.Column)
	}

	was, now = smallestChange(was, now)
	if was == nil {
		return bytes.Clone(src), nil
	}

	start, end, ok := byteSpan(pristineSet.File(pristine.FileStart), was)
	if !ok {
		return nil, fmt.Errorf("failed to locate the mutated code at %s:%d:%d", filename, mutant.Line, mutant.Column)
	}

	var text bytes.Buffer

	cfg := printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 8}
	if err := cfg.Fprint(&text, workSet, now); err != nil {
		return nil, fmt.Errorf("failed to write mutated code: %w", err)
	}

	if needsParens(pristine, was, now) {
		text = *bytes.NewBufferString("(" + text.String() + ")")
	}

	out := make([]byte, 0, len(src)+text.Len())
	out = append(out, src[:start]...)
	out = append(out, text.Bytes()...)

	if bytes.Count(text.Bytes(), []byte{'\n'}) != bytes.Count(src[start:end], []byte{'\n'}) &&
		!loopFollows(filename, pristine, pristineSet.File(pristine.FileStart), end) {
		pos := pristineSet.PositionFor(pristine.FileStart+token.Pos(end), false)
		out = fmt.Appendf(out, "/*line :%d:%d*/", pos.Line, pos.Column)
	}

	return append(out, src[end:]...), nil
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
func needsParens(file *ast.File, was, now ast.Node) bool {
	bin, ok := now.(*ast.BinaryExpr)
	if !ok {
		return false
	}

	var parent *ast.BinaryExpr

	ast.Inspect(file, func(n ast.Node) bool {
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
