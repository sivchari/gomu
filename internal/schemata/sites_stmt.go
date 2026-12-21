package schemata

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

// Reasons a statement or literal is not switched, which are shown to the user.
const (
	reasonUnknownLitType = "the type of the literal is unknown"
	reasonLitTypeName    = "the type of the literal cannot be written"
)

// block prepares a site for a block whose statements are removed.
//
// A function body is left by a return placed in front of its statements, and a
// loop body by a continue, so that nothing is wrapped. Any other block is
// wrapped as a whole. A function that returns values has no site: without its
// statements it does not compile on its own either.
func (b *builder) block(s *site, n *ast.BlockStmt, nc nodeContext) string {
	if len(s.vars) != 1 || s.vars[0].in.Mutant.Type != typeEmptyBlock {
		return reasonUnsupportedMutant
	}

	if len(n.List) == 0 {
		return "the block has no statement"
	}

	switch p := nc.parent().(type) {
	case *ast.FuncDecl:
		return b.funcBody(s, p.Type)
	case *ast.FuncLit:
		return b.funcBody(s, p.Type)
	case *ast.ForStmt, *ast.RangeStmt:
		s.form = formBlockContinue
	case *ast.IfStmt, *ast.BlockStmt, *ast.CaseClause, *ast.CommClause, *ast.LabeledStmt:
		s.form = formBlockWrap
	case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
		return b.switchBody(s, nc)
	default:
		return "the block is not the body of a function or a statement"
	}

	return ""
}

// switchBody prepares a site for the body of a switch, type switch or select
// that is emptied.
//
// The site is the whole statement. While the mutant is on, only what an emptied
// statement still evaluates runs, which is its init statement and tag; the
// statement as it was is the other branch, so that its labels, breaks and
// fallthroughs stay where they were.
func (b *builder) switchBody(s *site, nc nodeContext) string {
	stmt, ok := nc.parent().(ast.Stmt)
	if !ok {
		return reasonUnsupportedMutant
	}

	if _, labeled := nc.ancestor(1).(*ast.LabeledStmt); labeled {
		// A label would name the if statement, and no break could end the switch by it.
		return "a labeled switch or select"
	}

	if !inStmtList(stmt, nc.parents[:len(nc.parents)-1]) {
		return reasonNotInBlock
	}

	if ts, ok := stmt.(*ast.TypeSwitchStmt); ok {
		if _, declares := ts.Assign.(*ast.AssignStmt); declares {
			// Emptied, the variable is declared and not used.
			return "a type switch that declares a variable"
		}
	}

	if b.callsRecover(stmt) {
		return "the code calls recover"
	}

	s.node = stmt
	s.start, s.end, _ = offsets(s.file.tok, stmt)
	s.form = formSwitchEmpty

	return ""
}

// funcBody prepares a site for the body of a function of type ft.
func (b *builder) funcBody(s *site, ft *ast.FuncType) string {
	if ft.Results != nil && len(ft.Results.List) > 0 {
		return "the function returns values"
	}

	s.form = formBlockReturn

	return ""
}

// caseBody prepares a site for a case clause whose statements are removed.
//
// A break in front of the statements ends the switch, as an empty clause does;
// it also stops a fallthrough at the end of the clause, which the removal
// takes away as well.
func (b *builder) caseBody(s *site, n *ast.CaseClause) string {
	if len(s.vars) != 1 || s.vars[0].in.Mutant.Type != typeSwitchBody {
		return reasonUnsupportedMutant
	}

	if len(n.Body) == 0 {
		return "the clause has no statement"
	}

	s.form = formCaseBreak

	return ""
}

// removal prepares a site for a statement that is removed and nothing else.
func (b *builder) removal(s *site, nc nodeContext, typ string) string {
	if !nc.inStmtList && !nc.inPost {
		return reasonNotInBlock
	}

	s.post = nc.inPost

	if reason := s.takeRemoval(typ); reason != "" {
		return reason
	}

	if len(s.vars) != 0 {
		return "unsupported mutant type " + s.vars[0].in.Mutant.Type
	}

	s.form = formPlain

	return ""
}

// literal prepares a site for a string or integer literal that is replaced by
// another value.
func (b *builder) literal(s *site, n *ast.BasicLit, nc nodeContext) string {
	for i := range s.vars {
		v := &s.vars[i]

		switch {
		case v.in.Mutant.Type == typeStringLit && n.Kind == token.STRING:
		case v.in.Mutant.Type == typeBoundary && n.Kind == token.INT:
		default:
			return "unsupported mutant type " + v.in.Mutant.Type
		}

		if v.in.Mutant.Original != n.Value {
			return "the literal differs from the mutant"
		}
	}

	if reason := b.valueContext(n, nc); reason != "" {
		return reason
	}

	for i := range s.vars {
		if b.isShiftCount(n, nc) {
			// go/types leaves the count untyped; the language converts a
			// constant count to uint.
			s.vars[i].typ = "uint"
			s.vars[i].text = s.vars[i].in.Mutant.Mutated

			continue
		}

		if reason := b.setLiteral(s.file, &s.vars[i], n); reason != "" {
			return reason
		}
	}

	s.form = formSel

	return ""
}

// isShiftCount reports whether the literal n is the count of a shift
// expression and go/types has left it untyped. A shift assignment is not one:
// its operator is replaced by others that give the count another type.
func (b *builder) isShiftCount(n *ast.BasicLit, nc nodeContext) bool {
	if t := b.typeOf(n); t == nil || !isUntyped(t) {
		return false
	}

	p, ok := nc.parent().(*ast.BinaryExpr)

	return ok && (p.Op == token.SHL || p.Op == token.SHR) && p.Y == ast.Expr(n)
}

// setLiteral records on v the value and the type that replace lit.
func (b *builder) setLiteral(fi *fileInfo, v *variant, lit *ast.BasicLit) string {
	t := b.typeOf(lit)
	if t == nil || isUntyped(t) {
		return reasonUnknownLitType
	}

	name, ok := b.typeText(fi, t)
	if !ok {
		return reasonLitTypeName
	}

	v.typ = name
	v.text = v.in.Mutant.Mutated

	return ""
}

// valueContext reports why the constant e, which stands where nc says, cannot be
// replaced by a call, or "". A call is not a constant, so a value that has to be
// one, or that is part of a constant expression which the compiler evaluates
// with more precision than the type of the value has, stays as it is.
func (b *builder) valueContext(e ast.Expr, nc nodeContext) string {
	switch p := nc.parent().(type) {
	case *ast.ImportSpec:
		return "an import path"
	case *ast.Field:
		return "a struct tag"
	case *ast.ArrayType:
		return "an array length"
	case *ast.CaseClause:
		// Case values need not be constants, and a constant is converted to
		// the type of the tag as an argument is to the type of its parameter.
		if _, ok := nc.ancestor(2).(*ast.SwitchStmt); !ok || !slices.Contains(p.List, e) {
			return "a case of a type switch"
		}
	case *ast.ValueSpec:
		if decl, ok := nc.ancestor(1).(*ast.GenDecl); ok && decl.Tok == token.CONST {
			return "a constant declaration"
		}
	case *ast.KeyValueExpr:
		if p.Key != e {
			break
		}

		if lit, ok := nc.ancestor(1).(*ast.CompositeLit); ok {
			if t := b.typeOf(lit); t == nil {
				return "the type of the composite literal is unknown"
			} else if _, isMap := t.Underlying().(*types.Map); !isMap {
				return "an index of an array or slice literal"
			}
		}
	}

	for k := range nc.parents {
		e, ok := nc.ancestor(k).(ast.Expr)
		if !ok {
			break
		}

		if tv, ok := b.pkg.Info.Types[e]; ok && tv.Value != nil {
			return "part of a constant expression"
		}
	}

	return ""
}

// needsTerminator reports whether s may leave the function that contains it
// without a terminating statement at its end: a statement that is skipped, a
// block that is skipped, or a break out of a switch.
func (s *site) needsTerminator() bool {
	if s.fnBody == nil {
		return false
	}

	switch s.form {
	case formPlain, formBlockWrap, formCaseBreak, formSwitchEmpty:
		return true
	}

	return s.rm != nil
}
