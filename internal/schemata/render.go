package schemata

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// renderer writes one rewritten file.
type renderer struct {
	b   *builder
	fi  *fileInfo
	buf bytes.Buffer
	// tails are the offsets of the closing braces of the function bodies that
	// end in a statement no function can end in.
	tails map[int]bool
	// marks maps the offset just inside the opening brace of a recorded function
	// body to the statement that marks entering it, and markAt lists the offsets
	// in order.
	marks  map[int]string
	markAt []int
	// plain is set for a file with no site, which does not need the language
	// version the helpers need.
	plain bool
	// drop holds the two newlines after the package clause that are left out
	// where dropped is set, in place of the line directive of the header.
	drop    [2]int
	dropped bool
	// inPlace is the line of the file header that the build line replaces, or
	// the zero span.
	inPlace span
	// guard is set for a file whose loops must have one variable for all
	// iterations. directives are the sites that have written a line directive,
	// and culprits those of them in front of the first loop that follows one.
	guard      bool
	directives []*site
	culprits   []*site
}

// terminator is written at the end of a function that returns values and has
// a statement removed or skipped at run time. Without the statement the
// function may no longer end in a terminating statement, which the compiler
// rejects; it cannot be reached by a mutant that compiles on its own.
const terminator = "; panic(\"gomu: unreachable\") "

// noStatement is left in a header where an init statement was. It does nothing,
// and unlike nothing at all it is ended as a statement is, by a semicolon or by
// the end of its line.
const noStatement = "_ = 0"

// render rewrites fi from the live sites it holds, leaving to the overlay
// engine the sites that would write a line directive in front of a loop that
// must keep one variable for all iterations.
func (b *builder) render(fi *fileInfo) {
	for {
		if b.renderOnce(fi) {
			return
		}
	}
}

// renderOnce rewrites fi. It returns false after it has demoted sites, which
// asks for the file to be rendered again.
func (b *builder) renderOnce(fi *fileInfo) bool {
	var live []*site

	for _, s := range fi.sites {
		s.spans = nil
		s.kids = nil

		if s.demoted == "" {
			live = append(live, s)
		}
	}

	r := &renderer{b: b, fi: fi, tails: make(map[int]bool), marks: make(map[int]string), plain: len(live) == 0}

	if len(live) == 0 && len(fi.entries) == 0 {
		r.buf.Write(fi.src)
		fi.out = r.buf.Bytes()

		return true
	}

	r.guard = len(live) > 0 && b.keepsLoopVars(fi)

	// The import goes on the line of the package clause, so no line moves.
	_, clauseEnd, _ := offsets(fi.tok, fi.ast.Name)

	if b.upgrade && fi.constraint == (span{}) && len(live) > 0 {
		r.drop, r.dropped = newlinesAfter(fi.src, clauseEnd)

		if !r.dropped {
			at, ok := freeHeaderLine(fi.src, fi.tok.Offset(fi.ast.Package))
			if !ok && r.guard {
				demote(live, lineDirectiveReason)

				return false
			}

			r.inPlace = at
		}
	}

	for _, e := range fi.entries {
		r.marks[e.offset] = fmt.Sprintf("%s.Fn(%d);", rtAlias, e.key)
		r.markAt = append(r.markAt, e.offset)
	}

	slices.Sort(r.markAt)
	r.markAt = slices.Compact(r.markAt)

	for _, s := range live {
		if s.needsTerminator() {
			r.tails[fi.tok.Offset(s.fnBody.Rbrace)] = true
		}
	}

	r.header(clauseEnd)
	r.lit("; import %s %q", rtAlias, b.plan.RuntimeImport)

	kids := nest(withMoves(live))

	if r.dropped {
		r.lit("; ")
		r.raw(clauseEnd, r.drop[0])
		r.raw(r.drop[0]+1, r.drop[1])
		r.text(r.drop[1]+1, len(fi.src), kids)
	} else {
		r.text(clauseEnd, len(fi.src), kids)
	}

	fi.out = r.buf.Bytes()

	if len(r.culprits) > 0 {
		demote(r.culprits, lineDirectiveReason)

		return false
	}

	return true
}

// demote leaves each of sites to the overlay engine, for reason.
func demote(sites []*site, reason string) {
	for _, s := range sites {
		s.demoted = reason
	}
}

// outerFirst orders sites by start, the outer one of two first.
func outerFirst(x, y *site) int {
	return cmp.Or(x.start-y.start, y.end-x.end)
}

// withMoves adds to sites, which are ordered by outerFirst, one for each
// statement that a site is written in front of. It comes before the sites of
// that statement itself, so that it holds them.
func withMoves(sites []*site) []*site {
	first := slices.IndexFunc(sites, func(s *site) bool { return s.front != nil })
	if first < 0 {
		return sites
	}

	all := make([]*site, 0, len(sites)+1)

	for _, s := range sites[first:] {
		if s.front == nil {
			continue
		}

		w := &site{file: s.file, moved: s}
		w.start, w.end, _ = offsets(s.file.tok, s.front)
		all = append(all, w)
	}

	all = append(all, sites...)
	slices.SortStableFunc(all, outerFirst)

	return all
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

		r.raw(cur, k.start)
		r.site(k)

		cur = k.end
	}

	r.raw(cur, b)
}

// raw writes the original bytes [a, b), with the terminator in front of a
// closing brace that needs one, and the mark of entering a function behind its
// opening brace.
//
// A mark belongs to the end of the bytes that end with the brace, so it is
// written there even when the code that follows is a site that writes itself.
func (r *renderer) raw(a, b int) {
	if r.guard && len(r.directives) > 0 && r.culprits == nil && r.fi.hasLoop(a, b) {
		r.culprits = slices.Clone(r.directives)
	}

	type insertion struct {
		at   int
		text string
	}

	ins := make([]insertion, 0, len(r.tails)+1)

	for _, t := range r.markAt[searchInts(r.markAt, a+1):] {
		if t > b {
			break
		}

		ins = append(ins, insertion{t, r.marks[t]})
	}

	for t := range r.tails {
		if t >= a && t < b {
			ins = append(ins, insertion{t, terminator})
		}
	}

	// At one offset the mark, which follows the brace before it, comes first.
	slices.SortStableFunc(ins, func(x, y insertion) int { return x.at - y.at })

	for _, in := range ins {
		r.buf.Write(r.fi.src[a:in.at])
		r.buf.WriteString(in.text)

		a = in.at
	}

	r.buf.Write(r.fi.src[a:b])
}

// searchInts returns the index of the first element of the sorted xs that is not
// less than x.
func searchInts(xs []int, x int) int {
	i, _ := slices.BinarySearch(xs, x)

	return i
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
	switch {
	case s.moved != nil:
		r.move(s)

		return
	case s.front != nil:
		// Its statements are in front of the statement whose header it is in.
		// The newlines come first, where none ends a statement.
		r.newlines(s.start, s.end)
		r.lit(noStatement)

		return
	}

	begin := r.buf.Len()

	s.write(r)

	s.spans = append(s.spans, span{begin, r.buf.Len()})

	if bytes.Count(r.buf.Bytes()[begin:], []byte{'\n'}) != bytes.Count(r.fi.src[s.start:s.end], []byte{'\n'}) {
		r.lineDirective(s, s.end)
	}
}

// move writes the statement that w stands for in a block of its own, with the
// site of its init statement in front of it.
//
// The init statement runs once, before anything else of the statement, and
// declares nothing where it has a site, so in front of the statement it runs
// when it did and sees what it saw. Labels stay on the statement, for break and
// continue. A function literal would keep it in the header, but runtime.Caller
// and the stack of a panic would see that function.
func (r *renderer) move(w *site) {
	s := w.moved

	r.lit("{ ")

	begin := r.buf.Len()

	r.newlines(w.start, s.start)
	s.write(r)
	s.spans = append(s.spans, span{begin, r.buf.Len()})
	r.lit("; ")

	if bytes.IndexByte(r.buf.Bytes()[begin:], '\n') >= 0 {
		r.lineDirective(s, w.start)
	}

	r.text(w.start, w.end, w.kids)
	r.lit(" }")
}

// lineDirective writes the line directive of s that says the original continues
// at the offset off.
func (r *renderer) lineDirective(s *site, off int) {
	pos := r.fi.tok.PositionFor(r.fi.tok.Pos(off), false)
	r.lit("/*line :%d:%d*/", pos.Line, pos.Column)

	r.directives = append(r.directives, s)
}

// write emits the rewritten form of s.
//
// The post statement of a for loop is a simple statement, so the statements of
// the site go into a function literal that is called at once. It sees the
// variables of the loop as the statement itself does, including the copy that
// each iteration has since Go 1.22.
func (s *site) write(r *renderer) {
	if !s.post {
		s.writeStmts(r)

		return
	}

	r.lit("func() { ")
	s.writeStmts(r)
	r.lit(" }()")
}

// writeStmts emits s as the statements that take the place of the original one.
func (s *site) writeStmts(r *renderer) {
	switch s.form {
	case formAssign, formIncDec, formBranch, formPlain, formSwitchEmpty:
		s.writeHit(r, "", " ")
	}

	if s.rm != nil {
		r.lit("if gomuRT.Active != %d { ", s.rm.id)
		s.writeForm(r)
		r.lit(" }")

		return
	}

	s.writeForm(r)
}

// writeForm emits s without the check that removes it.
func (s *site) writeForm(r *renderer) {
	switch s.form {
	case formArith, formBit, formShift:
		s.writeTable(r, "Op")
	case formCmp:
		// A variant that forces the result marks the pass itself, so the
		// operator lookup does not.
		t, f := s.forcedIDs()
		if t == 0 && f == 0 {
			s.writeTable(r, "Op")

			break
		}

		s.writeForced(r, t, f, func() { s.writeTable(r, "OpQ") })
	case formForce:
		t, f := s.forcedIDs()
		s.writeForced(r, t, f, func() { r.text(s.start, s.end, s.kids) })
	case formLogic:
		s.writeLogic(r)
	case formCmpXor:
		r.lit("((")
		r.text(s.start, s.end, s.kids)
		r.lit(") != %s.Is(%d))", rtAlias, s.lo())
	case formAnd, formOr:
		n, _ := s.node.(*ast.BinaryExpr)
		cmp := "!="

		if s.form == formOr {
			cmp = "=="
		}

		f := fmt.Sprintf("(gomuRT.Active == %d)", s.lo())

		r.lit("(%s.Is(%d) %s ((", rtAlias, s.lo(), cmp)
		r.node(n.X, s.kids)
		r.lit(") %s %s && (", cmp, f)
		r.gap(n.X, n.Y)
		r.node(n.Y, s.kids)
		r.lit(") %s %s))", cmp, f)
	case formNot:
		n, _ := s.node.(*ast.UnaryExpr)

		r.lit("((")
		r.node(n.X, s.kids)
		r.lit(") == %s.Is(%d))", rtAlias, s.lo())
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
		r.copyOf(n.X, s.kids)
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
	case formPlain:
		r.text(s.start, s.end, s.kids)
	case formBlockWrap:
		s.writeBlock(r, " if gomuRT.Active != %d {", " }")
	case formBlockReturn:
		s.writeBlock(r, " if gomuRT.Active == %d { return };", "")
	case formBlockContinue:
		s.writeBlock(r, " if gomuRT.Active == %d { continue };", "")
	case formCaseBreak:
		n, _ := s.node.(*ast.CaseClause)

		colon := r.fi.tok.Offset(n.Colon) + 1

		r.text(s.start, colon, s.kids)
		s.writeHit(r, " ", "")
		r.lit(" if gomuRT.Active == %d { break };", s.lo())
		r.text(colon, s.end, s.kids)
	case formSwitchEmpty:
		s.writeSwitchEmpty(r)
	case formSel:
		for _, v := range s.vars {
			r.lit("gomuRT.Sel[%s](%d, ", v.typ, v.id)
		}

		r.text(s.start, s.end, s.kids)

		for i := len(s.vars) - 1; i >= 0; i-- {
			r.lit(", %s)", oneLine([]byte(s.vars[i].text)))
		}
	}
}

// writeSwitchEmpty writes the statement of s twice: emptied while the mutant is
// on, and as it is otherwise.
func (s *site) writeSwitchEmpty(r *renderer) {
	var body *ast.BlockStmt

	switch n := s.node.(type) {
	case *ast.SwitchStmt:
		body = n.Body
	case *ast.TypeSwitchStmt:
		body = n.Body
	case *ast.SelectStmt:
		body = n.Body
	}

	open := r.fi.tok.Offset(body.Lbrace)

	r.lit("if gomuRT.Active == %d { ", s.lo())
	r.copyText(s.start, open, s.kids)
	r.lit("{} } else { ")
	r.text(s.start, s.end, s.kids)
	r.lit(" }")
}

// writeTable writes the call of the helper of s, which takes the operator
// from the operator table through the lookup function lookup.
func (s *site) writeTable(r *renderer, lookup string) {
	n, _ := s.node.(*ast.BinaryExpr)
	name, _ := opName(s.orig)

	r.lit("%s(gomuRT.%s(%d, %d, %s), ", s.fn, lookup, s.lo(), s.hi(), name)
	r.node(n.X, s.kids)
	r.lit(", ")
	r.gap(n.X, n.Y)
	r.node(n.Y, s.kids)
	r.lit(")")
}

// writeForced writes the expression that is true while the variant t is on,
// false while the variant f is on, and what write writes otherwise. write is
// not run while t or f is on, so nothing in the original is evaluated then.
// A variant that is 0 does not exist.
func (s *site) writeForced(r *renderer, t, f int, write func()) {
	r.lit("(%s.HitB(%d, %d) && (", rtAlias, s.lo(), s.hi())

	switch {
	case t != 0 && f != 0:
		r.lit("(gomuRT.Active == %d) || (gomuRT.Active != %d && (", t, f)
		write()
		r.lit("))")
	case t != 0:
		r.lit("(gomuRT.Active == %d) || (", t)
		write()
		r.lit(")")
	default:
		r.lit("(gomuRT.Active != %d) && (", f)
		write()
		r.lit(")")
	}

	r.lit("))")
}

// writeLogic writes "x && y" or "x || y" with the variants that replace it by
// x, by y, by a constant, or by a comparison of x and y.
//
// Each operand is written once, with the sites inside it, and runs only where
// the active variant needs it: x is skipped while y or the constant is on, y
// while x or the constant is on. The comparison needs both operands whatever
// they are, which the short-circuit form cannot give, so it has a copy of the
// operands as they are in the original. Only one variant is on at a time, so
// no site inside the copy can be.
func (s *site) writeLogic(r *renderer) {
	n, _ := s.node.(*ast.BinaryExpr)
	and := n.Op == token.LAND

	var left, right, force, cmp int

	for i := range s.vars {
		v := &s.vars[i]

		switch m := v.in.Mutant.Mutated; {
		case m == litLeft:
			left = v.id
		case m == litRight:
			right = v.id
		case v.forces():
			force = v.id
		default:
			cmp = v.id
		}
	}

	xGuards, yGuards := logicGuards(and, left, right, force)

	r.lit("(%s.HitB(%d, %d) && (", rtAlias, s.lo(), s.hi())

	if cmp != 0 {
		r.lit("(gomuRT.Active != %d && ", cmp)
	}

	r.lit("(")
	s.writeGuarded(r, n.X, xGuards)
	r.lit(" %s ", n.Op)
	r.gap(n.X, n.Y)
	s.writeGuarded(r, n.Y, yGuards)
	r.lit(")")

	if cmp != 0 {
		op := token.EQL
		if !and {
			op = token.NEQ
		}

		r.lit(") || (gomuRT.Active == %d && (", cmp)
		r.lit("(")
		r.copyOf(n.X, nil)
		r.lit(") %s (", op)
		r.copyOf(n.Y, nil)
		r.lit("))")
		r.lit(")")
	}

	r.lit("))")
}

// logicGuards returns the guards of the operands x and y of a conjunction or,
// if and is false, of a disjunction, for the variants that keep x (left), keep
// y (right) or replace the expression by a constant (force).
//
// A conjunction is true for the operand it does not look at, so the variant
// that keeps y makes x true, and the one that keeps x makes y true. A
// disjunction is false for it. The constant is the other value.
func logicGuards(and bool, left, right, force int) (x, y []string) {
	guard := func(id int, format string) []string {
		if id == 0 {
			return nil
		}

		return []string{fmt.Sprintf(format, id)}
	}

	if and {
		x = append(guard(right, "gomuRT.Active == %d || "), guard(force, "gomuRT.Active != %d && ")...)
		y = guard(left, "gomuRT.Active == %d || ")
	} else {
		x = append(guard(force, "gomuRT.Active == %d || "), guard(right, "gomuRT.Active != %d && ")...)
		y = guard(left, "gomuRT.Active != %d && ")
	}

	return x, y
}

// writeGuarded writes operand behind the guards, the first one outermost: each
// is "<condition> || " or "<condition> && ".
func (s *site) writeGuarded(r *renderer, operand ast.Expr, guards []string) {
	for _, g := range guards {
		r.lit("(%s", g)
	}

	r.lit("(")
	r.node(operand, s.kids)
	r.lit(")")

	for range guards {
		r.lit(")")
	}
}

// writeHit writes the statement that marks a pass over s, with lead in front
// of it and trail behind.
func (s *site) writeHit(r *renderer, lead, trail string) {
	r.lit("%s%s.Hit(%d, %d);%s", lead, rtAlias, s.first(), s.last(), trail)
}

// writeBlock writes a block with head after its opening brace and tail before
// its closing one, both with the ID of the site in them.
func (s *site) writeBlock(r *renderer, head, tail string) {
	n, _ := s.node.(*ast.BlockStmt)

	open, closing := r.fi.tok.Offset(n.Lbrace), r.fi.tok.Offset(n.Rbrace)

	r.text(s.start, open+1, nil)
	s.writeHit(r, " ", "")
	r.lit(head, s.lo())
	r.text(open+1, closing, s.kids)
	r.lit("%s", tail)
	r.text(closing, s.end, nil)
}

// writeAssign writes "if gomuRT.Active == 1 { x -= y } else if ... else { x += y }".
func (s *site) writeAssign(r *renderer) {
	n, _ := s.node.(*ast.AssignStmt)

	for i, v := range s.vars {
		if i > 0 {
			r.lit(" else ")
		}

		r.lit("if gomuRT.Active == %d { ", v.id)
		r.copyOf(n.Lhs[0], s.kids)
		r.lit(" %s ", v.text)
		r.copyOf(n.Rhs[0], s.kids)
		r.lit(" }")
	}

	r.lit(" else { ")
	r.node(n.Lhs[0], s.kids)
	r.lit(" %s ", s.orig)
	r.gap(n.Lhs[0], n.Rhs[0])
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
		if v.in.Mutant.Mutated == litTrue {
			forceTrue = v.id
		} else {
			forceFalse = v.id
		}
	}

	r.text(s.start, condStart, s.kids)
	r.lit("%s.HitB(%d, %d) && (", rtAlias, s.first(), s.last())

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

	r.lit(")")
	r.text(condEnd, s.end, s.kids)
}

// writeReturn writes the return statement with each result that has a variant
// replaced by the code that selects between the variant and the original.
func (s *site) writeReturn(r *renderer) {
	n, _ := s.node.(*ast.ReturnStmt)

	vars := slices.Clone(s.vars)
	slices.SortFunc(vars, func(x, y variant) int { return x.in.Mutant.Operand - y.in.Mutant.Operand })

	cur := s.start

	for _, v := range vars {
		start, end, _ := offsets(r.fi.tok, n.Results[v.in.Mutant.Operand])

		r.text(cur, start, s.kids)

		switch v.in.Mutant.Type {
		case typeErrorNilify:
			r.lit("gomuRT.Err(%d, ", v.id)
			r.text(start, end, s.kids)
			r.lit(")")
		case typeReturnZero:
			r.lit("gomuRT.Sel[%s](%d, ", v.typ, v.id)
			r.text(start, end, s.kids)
			r.lit(", %s)", oneLine([]byte(v.text)))
		case typeReturnBool:
			// true while the variant is off, false while it is on, and the
			// other way round for false: no helper, no type.
			not := ""
			if v.in.Mutant.Original == litTrue {
				not = "!"
			}

			r.lit("%s%s.Is(", not, rtAlias)
			r.newlines(start, end)
			r.lit("%d)", v.id)
		}

		cur = end
	}

	r.text(cur, s.end, s.kids)
}

// String describes the site for diagnostics.
func (s *site) String() string {
	members := s.members()

	ids := make([]string, len(members))
	for i, v := range members {
		ids[i] = fmt.Sprint(v.id)
	}

	return fmt.Sprintf("%s@%d-%d[%s]", kindOf(s.node), s.start, s.end, strings.Join(ids, ","))
}
