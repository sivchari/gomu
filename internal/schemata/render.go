package schemata

import (
	"bytes"
	"fmt"
	"go/ast"
	"slices"
	"strings"
)

// renderer writes one rewritten file.
type renderer struct {
	b   *builder
	fi  *fileInfo
	buf bytes.Buffer
}

// render rewrites fi from the live sites it holds.
func (b *builder) render(fi *fileInfo) {
	var live []*site

	for _, s := range fi.sites {
		s.spans = nil
		s.kids = nil

		if s.demoted == "" {
			live = append(live, s)
		}
	}

	r := &renderer{b: b, fi: fi}

	if len(live) == 0 {
		r.buf.Write(fi.src)
		fi.out = r.buf.Bytes()

		return
	}

	// The import goes on the line of the package clause, so no line moves.
	_, clauseEnd, _ := offsets(fi.tok, fi.ast.Name)

	r.header(clauseEnd)
	r.lit("; import %s %q", rtAlias, b.plan.RuntimeImport)
	r.text(clauseEnd, len(fi.src), nest(live))

	fi.out = r.buf.Bytes()
}

// nest links each site to the sites directly inside it and returns the sites
// that are inside no other. sites must be ordered by start, outer first.
func nest(sites []*site) []*site {
	var top []*site

	stack := make([]*site, 0, len(sites))

	for _, s := range sites {
		for len(stack) > 0 && stack[len(stack)-1].end <= s.start {
			stack = stack[:len(stack)-1]
		}

		if len(stack) == 0 {
			top = append(top, s)
		} else {
			parent := stack[len(stack)-1]
			parent.kids = append(parent.kids, s)
		}

		stack = append(stack, s)
	}

	return top
}

// lit writes text that is not in the original.
func (r *renderer) lit(format string, args ...any) {
	fmt.Fprintf(&r.buf, format, args...)
}

// text writes the original bytes [a, b), with the sites in kids that lie in
// that range written in place of the code they stand for.
func (r *renderer) text(a, b int, kids []*site) {
	cur := a

	for _, k := range kids {
		if k.start < cur || k.end > b {
			continue
		}

		r.buf.Write(r.fi.src[cur:k.start])
		r.site(k)

		cur = k.end
	}

	r.buf.Write(r.fi.src[cur:b])
}

// node writes the original code of n, with the sites inside it rewritten.
func (r *renderer) node(n ast.Node, kids []*site) {
	start, end, _ := offsets(r.fi.tok, n)
	r.text(start, end, kids)
}

// site writes s in place of the code it stands for. Where the new text has a
// different number of lines than the original, a line directive tells the
// compiler where the original continues, so that the positions of everything
// after the site, and so of every panic and test failure, are those of the
// original file.
func (r *renderer) site(s *site) {
	begin := r.buf.Len()

	s.write(r)

	s.spans = append(s.spans, span{begin, r.buf.Len()})

	if bytes.Count(r.buf.Bytes()[begin:], []byte{'\n'}) != bytes.Count(r.fi.src[s.start:s.end], []byte{'\n'}) {
		pos := r.fi.tok.PositionFor(r.fi.tok.Pos(s.end), false)
		r.lit("/*line :%d:%d*/", pos.Line, pos.Column)
	}
}

// write emits the rewritten form of s.
func (s *site) write(r *renderer) {
	switch s.form {
	case formArith, formBit, formShift, formCmp:
		n, _ := s.node.(*ast.BinaryExpr)
		name, _ := opName(s.orig)

		r.lit("%s(gomuRT.Op(%d, %d, %s), ", s.fn, s.lo(), s.hi(), name)
		r.node(n.X, s.kids)
		r.lit(", ")
		r.node(n.Y, s.kids)
		r.lit(")")
	case formCmpXor:
		r.lit("((")
		r.text(s.start, s.end, s.kids)
		r.lit(") != (gomuRT.Active == %d))", s.lo())
	case formAnd, formOr:
		n, _ := s.node.(*ast.BinaryExpr)
		cmp := "!="

		if s.form == formOr {
			cmp = "=="
		}

		f := fmt.Sprintf("(gomuRT.Active == %d)", s.lo())

		r.lit("(%s %s ((", f, cmp)
		r.node(n.X, s.kids)
		r.lit(") %s %s && (", cmp, f)
		r.node(n.Y, s.kids)
		r.lit(") %s %s))", cmp, f)
	case formNot:
		n, _ := s.node.(*ast.UnaryExpr)

		r.lit("((")
		r.node(n.X, s.kids)
		r.lit(") == (gomuRT.Active == %d))", s.lo())
	case formNeg:
		n, _ := s.node.(*ast.UnaryExpr)

		r.lit("gomuRT.Neg(%d, ", s.lo())
		r.node(n.X, s.kids)
		r.lit(")")
	case formAssign:
		s.writeAssign(r)
	case formIncDec:
		n, _ := s.node.(*ast.IncDecStmt)

		r.lit("if gomuRT.Active == %d { ", s.lo())
		r.node(n.X, s.kids)
		r.lit("%s } else { ", s.vars[0].text)
		r.node(n.X, s.kids)
		r.lit("%s }", s.orig)
	case formIf:
		n, _ := s.node.(*ast.IfStmt)
		s.writeCond(r, n.Cond)
	case formFor:
		n, _ := s.node.(*ast.ForStmt)
		s.writeCond(r, n.Cond)
	case formBranch:
		r.lit("if gomuRT.Active == %d { %s } else { %s }", s.lo(), s.vars[0].text, s.orig)
	case formReturn:
		s.writeReturn(r)
	}
}

// writeAssign writes "if gomuRT.Active == 1 { x -= y } else if ... else { x += y }".
func (s *site) writeAssign(r *renderer) {
	n, _ := s.node.(*ast.AssignStmt)

	for i, v := range s.vars {
		if i > 0 {
			r.lit(" else ")
		}

		r.lit("if gomuRT.Active == %d { ", v.id)
		r.node(n.Lhs[0], s.kids)
		r.lit(" %s ", v.text)
		r.node(n.Rhs[0], s.kids)
		r.lit(" }")
	}

	r.lit(" else { ")
	r.node(n.Lhs[0], s.kids)
	r.lit(" %s ", s.orig)
	r.node(n.Rhs[0], s.kids)
	r.lit(" }")
}

// writeCond writes the node of s with cond replaced by an expression that is
// true or false while the matching variant is active, and cond otherwise. cond
// is evaluated at most once, and not at all while a variant is active.
func (s *site) writeCond(r *renderer, cond ast.Expr) {
	condStart, condEnd, _ := offsets(r.fi.tok, cond)

	var forceTrue, forceFalse int

	for _, v := range s.vars {
		if v.in.Mutant.Mutated == "true" {
			forceTrue = v.id
		} else {
			forceFalse = v.id
		}
	}

	r.text(s.start, condStart, s.kids)

	switch {
	case forceTrue != 0 && forceFalse != 0:
		r.lit("(gomuRT.Active == %d) || (gomuRT.Active != %d && (", forceTrue, forceFalse)
		r.text(condStart, condEnd, s.kids)
		r.lit("))")
	case forceTrue != 0:
		r.lit("(gomuRT.Active == %d) || (", forceTrue)
		r.text(condStart, condEnd, s.kids)
		r.lit(")")
	default:
		r.lit("(gomuRT.Active != %d) && (", forceFalse)
		r.text(condStart, condEnd, s.kids)
		r.lit(")")
	}

	r.text(condEnd, s.end, s.kids)
}

// writeReturn writes the return statement with each named result wrapped in
// gomuErr.
func (s *site) writeReturn(r *renderer) {
	n, _ := s.node.(*ast.ReturnStmt)

	vars := slices.Clone(s.vars)
	slices.SortFunc(vars, func(x, y variant) int { return x.in.Mutant.Operand - y.in.Mutant.Operand })

	cur := s.start

	for _, v := range vars {
		start, end, _ := offsets(r.fi.tok, n.Results[v.in.Mutant.Operand])

		r.text(cur, start, s.kids)
		r.lit("gomuRT.Err(%d, ", v.id)
		r.text(start, end, s.kids)
		r.lit(")")

		cur = end
	}

	r.text(cur, s.end, s.kids)
}

// String describes the site for diagnostics.
func (s *site) String() string {
	ids := make([]string, len(s.vars))
	for i, v := range s.vars {
		ids[i] = fmt.Sprint(v.id)
	}

	return fmt.Sprintf("%s@%d-%d[%s]", kindOf(s.node), s.start, s.end, strings.Join(ids, ","))
}
