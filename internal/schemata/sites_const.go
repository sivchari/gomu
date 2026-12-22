package schemata

import (
	"bytes"
	"go/ast"
	"go/token"

	"github.com/sivchari/gomu/internal/mutation"
)

// Reasons a constant expression is not switched, which are shown to the user.
const (
	reasonConstExpr     = "part of a constant expression"
	reasonConstType     = "the type of the constant expression is unknown"
	reasonConstTypeName = "the type of the constant expression cannot be written"
)

// constRoot returns the largest constant expression that holds nc.node, with
// the place it stands in, if nc.node is a part of one. A literal that is no
// part of a larger constant expression is not: it has a site of its own.
func (b *builder) constRoot(nc nodeContext) (nodeContext, bool) {
	switch nc.node.(type) {
	case *ast.BinaryExpr, *ast.UnaryExpr, *ast.BasicLit:
	default:
		return nodeContext{}, false
	}

	if !b.isConstant(nc.node) {
		return nodeContext{}, false
	}

	root := nc

	for len(root.parents) > 0 {
		p := root.parent()
		if !b.isConstant(p) {
			break
		}

		root = nodeContext{node: p, parents: root.parents[:len(root.parents)-1]}
	}

	if _, lit := nc.node.(*ast.BasicLit); lit && root.node == nc.node {
		return nodeContext{}, false
	}

	return root, true
}

// isConstant reports whether n is an expression with a constant value.
func (b *builder) isConstant(n ast.Node) bool {
	e, ok := n.(ast.Expr)
	if !ok {
		return false
	}

	tv, ok := b.pkg.Info.Types[e]

	return ok && tv.Value != nil
}

// newConstSite builds the site for the constant expression at nc, whose parts
// inputs are the mutants of.
//
// The site is the whole constant expression: it is written once as it is and
// once with each mutant applied, where go/types has given it the type it has
// after the conversion its context asks for. A call of a helper takes the place
// of a constant, so contexts that need one, and those where a constant has
// a type of its own while the value of a call has not, are left out.
func (b *builder) newConstSite(fi *fileInfo, nc nodeContext, inputs []Input) (*site, string) {
	root, _ := nc.node.(ast.Expr)

	if reason := b.valueContext(root, nc); reason != "" {
		return nil, reasonConstExpr + ": " + reason
	}

	if isShiftOperand(nc) {
		return nil, reasonConstExpr + ": an operand of a shift"
	}

	t := b.typeOf(root)
	if t == nil || isUntyped(t) {
		return nil, reasonConstType
	}

	name, ok := b.typeText(fi, t)
	if !ok {
		return nil, reasonConstTypeName
	}

	s := &site{file: fi, node: root, fnBody: nc.valuedFunc(), form: formSel}
	s.start, s.end, _ = offsets(fi.tok, root)

	first := ""

	for _, in := range inputs {
		text, reason := b.mutatedConst(s, in)
		if reason != "" {
			if first == "" {
				first = reason
			}

			s.rejected = append(s.rejected, rejection{in: in, reason: reason})

			continue
		}

		s.vars = append(s.vars, variant{in: in, typ: name, text: text})
	}

	if len(s.vars) == 0 {
		return nil, first
	}

	return s, ""
}

// isShiftOperand reports whether the constant at nc is an operand or the count of
// a shift that is not constant itself, whose type depends on its operands.
func isShiftOperand(nc nodeContext) bool {
	switch p := nc.parent().(type) {
	case *ast.BinaryExpr:
		return p.Op == token.SHL || p.Op == token.SHR
	case *ast.AssignStmt:
		return p.Tok == token.SHL_ASSIGN || p.Tok == token.SHR_ASSIGN
	}

	return false
}

// mutatedConst returns the text of the constant expression of s with the
// mutant in applied, or why that cannot be told.
func (b *builder) mutatedConst(s *site, in Input) (string, string) {
	switch in.Mutant.Type {
	case typeArithBinary, typeBitBinary, typeCondBinary, typeLogicBinary, typeLogicNot, typeInvertNeg, typeStringLit, typeBoundary:
	default:
		return "", "unsupported mutant type " + in.Mutant.Type
	}

	src := s.file.src

	out, err := mutation.ApplyMutantToSourceKeepingLines(src, s.file.path, in.Mutant)
	if err != nil {
		return "", "the mutant cannot be applied: " + err.Error()
	}

	// Only the expression may differ from the original.
	end := s.end + len(out) - len(src)
	if end < s.start || end > len(out) || !bytes.Equal(out[:s.start], src[:s.start]) || !bytes.Equal(out[end:], src[s.end:]) {
		return "", "the mutant changes more than the constant expression"
	}

	return string(out[s.start:end]), ""
}
