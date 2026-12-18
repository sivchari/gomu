package mutation

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"
)

// nodeKind returns the AST type name of n without the package qualifier, for
// example "BinaryExpr".
func nodeKind(n ast.Node) string {
	return strings.TrimPrefix(fmt.Sprintf("%T", n), "*ast.")
}

// byteSpan returns the byte offsets [start, end) of n within f. It reports
// false when n has no position or lies outside f.
func byteSpan(f *token.File, n ast.Node) (start, end int, ok bool) {
	if f == nil || n == nil {
		return 0, 0, false
	}

	pos, endPos := n.Pos(), n.End()
	if !pos.IsValid() || endPos < pos {
		return 0, 0, false
	}

	if int(pos) < f.Base() || int(endPos) > f.Base()+f.Size() {
		return 0, 0, false
	}

	return f.Offset(pos), f.Offset(endPos), true
}

// locate stamps mutant with the identity of node, the AST node it was
// generated from, unless the mutator already did.
func locate(fset *token.FileSet, node ast.Node, mutant *Mutant) {
	if mutant.NodeType != "" {
		return
	}

	start, end, ok := byteSpan(fset.File(node.Pos()), node)
	if !ok {
		return
	}

	mutant.StartOffset = start
	mutant.EndOffset = end
	mutant.NodeType = nodeKind(node)
}

// matchesNode reports whether node is the AST node mutant was generated from.
// Mutants without a NodeType fall back to comparing Line:Column, which cannot
// tell apart nested nodes that start at the same position.
func matchesNode(fset *token.FileSet, f *token.File, node ast.Node, mutant Mutant) bool {
	if mutant.NodeType == "" {
		pos := fset.Position(node.Pos())

		return pos.Line == mutant.Line && pos.Column == mutant.Column
	}

	start, end, ok := byteSpan(f, node)
	if !ok || start != mutant.StartOffset || end != mutant.EndOffset {
		return false
	}

	return nodeKind(node) == mutant.NodeType
}
