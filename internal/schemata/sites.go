package schemata

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
)

// Mutant types the rewriter knows how to switch at run time. They are the Type
// values of the mutants the corresponding mutators produce.
const (
	typeArithBinary  = "arithmetic_binary"
	typeArithAssign  = "arithmetic_assign"
	typeArithIncDec  = "arithmetic_incdec"
	typeBitBinary    = "bitwise_binary"
	typeBitAssign    = "bitwise_assign"
	typeCondBinary   = "conditional_binary"
	typeLogicBinary  = "logical_binary"
	typeLogicNot     = "logical_not_removal"
	typeInvertNeg    = "invert_negatives"
	typeSelfAssign   = "remove_self_assignments"
	typeBranchCond   = "branch_condition"
	typeLoopCond     = "loop_condition"
	typeBreakCont    = "break_continue"
	typeErrorNilify  = "error_nilify"
	universeErrorStr = "error"

	typeEmptyBlock    = "empty_block"
	typeStmtRemoval   = "statement_removal"
	typeExprRemoval   = "expression_removal"
	typeAssignRemoval = "assignment_removal"
	typeSwitchBody    = "switch_case_body_removal"
	typeStringLit     = "string_literal"
	typeBoundary      = "boundary_value"
	typeReturnZero    = "return_zero_value"
	typeReturnBool    = "return_bool_literal"
)

// form is the shape of the code a site is rewritten to.
type form int

const (
	formArith         form = iota // gomuRT.ArithI/N(gomuRT.Op(lo, hi, op), x, y)
	formBit                       // gomuRT.Bit(gomuRT.Op(lo, hi, op), x, y)
	formShift                     // gomuRT.Shift(gomuRT.Op(lo, hi, op), x, y)
	formCmp                       // gomuRT.CmpO/E(gomuRT.Op(lo, hi, op), x, y)
	formCmpXor                    // ((x == y) != gomuRT.Is(id))
	formForce                     // a comparison that a variant forces to true or false
	formLogic                     // && or || with variants that replace it
	formAnd                       // short-circuit && that becomes ||, selected by gomuRT.Is(id)
	formOr                        // short-circuit || that becomes &&, selected by gomuRT.Is(id)
	formNot                       // ((x) == gomuRT.Is(id))
	formNeg                       // gomuRT.Neg(id, x)
	formAssign                    // if gomuRT.Active == id { x -= y } else { x += y }
	formIncDec                    // if gomuRT.Active == id { x-- } else { x++ }
	formIf                        // if gomuRT.HitB(lo, hi) && ((gomuRT.Active == t) || (gomuRT.Active != f && (cond))) {
	formFor                       // for gomuRT.HitB(lo, hi) && ((gomuRT.Active == t) || (gomuRT.Active != f && (cond))) {
	formBranch                    // if gomuRT.Active == id { continue } else { break }
	formReturn                    // return gomuRT.Err(id, err), or a result selected by gomuRT.Sel/Is
	formPlain                     // the statement itself, behind the removal check
	formBlockWrap                 // { if gomuRT.Active != id { ... } }
	formBlockReturn               // { if gomuRT.Active == id { return }; ... }
	formBlockContinue             // { if gomuRT.Active == id { continue }; ... }
	formCaseBreak                 // case x: if gomuRT.Active == id { break }; ...
	formSel                       // gomuRT.Sel[T](id, orig, alt)
	formSwitchEmpty               // if gomuRT.Active == id { switch init; tag {} } else { switch ... }
)

// variant is one mutant of a site.
type variant struct {
	in Input
	// id is the value of GOMU_ACTIVE that switches the variant on.
	id int
	// tok is the operator the variant selects through the operator table.
	tok token.Token
	// text is the replacement operator for the statement forms, and the
	// replacement literal for the literal forms.
	text string
	// typ is the type argument of the literal helper.
	typ string
}

// rejection is a mutant of a site that cannot be switched while the rest of
// the site can.
type rejection struct {
	in     Input
	reason string
}

// span is a half-open range of bytes of a rewritten file.
// Reasons a mutant cannot be switched, which are shown to the user.
const (
	reasonOperatorDiffers     = "the operator differs from the mutant"
	reasonUnsupportedOperator = "unsupported operator"
	reasonNotInBlock          = "not a statement of a block"
	reasonUnsupportedMutant   = "unsupported mutant type"
)

// Spellings of the boolean constants in mutants, and of the replacement of &&
// and || by one of their operands.
const (
	litTrue  = "true"
	litFalse = "false"
	litLeft  = "left operand"
	litRight = "right operand"
)

type span struct{ start, end int }

// site is one AST node that carries one or more mutants and is rewritten into
// a form that selects between them at run time.
type site struct {
	file       *fileInfo
	node       ast.Node
	start, end int // byte offsets of node in the original file
	form       form
	vars       []variant
	// fn is the helper called by the expression forms, with type arguments.
	fn string
	// orig is the node's own operator, for the forms that pass it to gomuRT.Op.
	orig token.Token
	// demoted is why the site is not rewritten; empty while it is.
	demoted string

	// rm is the variant that removes the statement, which wraps whatever the
	// rest of the site writes. It is not in vars.
	rm *variant
	// rejected are the mutants of the node that are left to the overlay.
	rejected []rejection
	// fnBody is the body of the function that contains the site, when that
	// function returns values.
	fnBody *ast.BlockStmt
	// post is set for the post statement of a for loop, which is written as the
	// call of a function literal that holds the statements of the site.
	post bool
	// front is set for the init statement of an if, a for or a switch: it is
	// that statement, with its labels, and the statements of the site are
	// written in front of it.
	front ast.Stmt
	// moved is set for what stands for such a statement in the tree of the file
	// being rendered, and is the site that is written in front of it.
	moved *site

	kids  []*site // directly nested live sites, ordered by start
	spans []span  // where the site was written in the rewritten file
}

// forces reports whether v replaces a comparison or a logical operator by a
// boolean constant.
func (v *variant) forces() bool {
	m := v.in.Mutant.Mutated

	return m == litTrue || m == litFalse
}

// onlyForced reports whether every variant of s replaces the expression by a
// boolean constant.
func onlyForced(s *site) bool {
	for i := range s.vars {
		if !s.vars[i].forces() {
			return false
		}
	}

	return true
}

// forcedIDs returns the IDs of the variants that force the expression to true
// and to false, 0 where there is none.
func (s *site) forcedIDs() (t, f int) {
	for i := range s.vars {
		v := &s.vars[i]

		switch v.in.Mutant.Mutated {
		case litTrue:
			t = v.id
		case litFalse:
			f = v.id
		}
	}

	return t, f
}

// members returns every variant of s: those in vars, then the removal.
func (s *site) members() []*variant {
	out := make([]*variant, 0, len(s.vars)+1)

	for i := range s.vars {
		out = append(out, &s.vars[i])
	}

	if s.rm != nil {
		out = append(out, s.rm)
	}

	return out
}

// takeRemoval moves the variant of type typ out of vars into rm.
func (s *site) takeRemoval(typ string) string {
	rest := s.vars[:0:0]

	for _, v := range s.vars {
		if v.in.Mutant.Type != typ {
			rest = append(rest, v)

			continue
		}

		if s.rm != nil {
			return "more than one removal of a statement"
		}

		s.rm = &variant{in: v.in}
	}

	s.vars = rest

	return ""
}

// lo and hi are the first and last ID of the site; its IDs are consecutive.
func (s *site) lo() int { return s.vars[0].id }
func (s *site) hi() int { return s.vars[len(s.vars)-1].id }

// first and last are the first and last ID of the site, the removal included.
func (s *site) first() int { return s.members()[0].id }
func (s *site) last() int {
	m := s.members()

	return m[len(m)-1].id
}

// key returns what the record of a run calls v: the site as a whole, or v
// alone where each variant is passed on its own.
func (s *site) key(v *variant) int {
	switch s.form {
	case formSel, formReturn:
		return v.id
	}

	return s.first()
}

// newSite builds the site for node from the mutants generated at it, or
// reports why they cannot be switched at run time. ctx is node's position in
// the tree.
func (b *builder) newSite(fi *fileInfo, nc nodeContext, inputs []Input) (*site, string) {
	if b.callsRecover(nc.node) {
		// recover only works when called directly by a deferred function, and
		// the position of a call in a rewritten expression is not worth the risk.
		return nil, "the code calls recover"
	}

	s := &site{file: fi, node: nc.node, fnBody: nc.valuedFunc()}
	s.start, s.end, _ = offsets(fi.tok, nc.node)

	for _, in := range inputs {
		s.vars = append(s.vars, variant{in: in})
	}

	var reason string

	switch n := nc.node.(type) {
	case *ast.BinaryExpr:
		reason = b.binary(s, n)
	case *ast.UnaryExpr:
		reason = b.unary(s, n)
	case *ast.AssignStmt:
		reason = b.assign(s, n, nc)
	case *ast.IncDecStmt:
		reason = b.incDec(s, n, nc)
	case *ast.IfStmt:
		reason = b.cond(s, n.Cond, typeBranchCond, formIf)
	case *ast.ForStmt:
		reason = b.cond(s, n.Cond, typeLoopCond, formFor)
	case *ast.BranchStmt:
		reason = b.branch(s, n, nc)
	case *ast.ReturnStmt:
		reason = b.returns(s, n, nc)
	case *ast.BlockStmt:
		reason = b.block(s, n, nc)
	case *ast.CaseClause:
		reason = b.caseBody(s, n)
	case *ast.BasicLit:
		reason = b.literal(s, n, nc)
	case *ast.ExprStmt:
		reason = b.removal(s, nc, typeExprRemoval)
	case *ast.DeferStmt, *ast.GoStmt, *ast.SendStmt:
		reason = b.removal(s, nc, typeStmtRemoval)
	default:
		reason = fmt.Sprintf("%T is not rewritten", nc.node)
	}

	if reason != "" {
		return nil, reason
	}

	return s, ""
}

// place records where the statements that take the place of the simple
// statement at nc are written, or reports why there is nowhere to write them.
func (s *site) place(nc nodeContext) string {
	switch {
	case nc.inStmtList:
		return ""
	case nc.inPost:
		s.post = true

		return ""
	}

	stmt, labels := nc.headed()

	switch {
	case stmt == nil:
		return reasonNotInBlock
	case nc.jumpedTo(labels):
		// The goto would run the statement without its init.
		return "a goto jumps to the statement"
	}

	s.front = stmt

	return ""
}

// callsRecover reports whether n contains a call of the builtin recover.
func (b *builder) callsRecover(n ast.Node) bool {
	found := false

	ast.Inspect(n, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return !found
		}

		if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "recover" {
			if _, builtin := b.pkg.Info.Uses[id].(*types.Builtin); builtin {
				found = true
			}
		}

		return !found
	})

	return found
}

// uniformType returns the single mutant Type of s's variants.
func uniformType(s *site) (string, bool) {
	t := s.vars[0].in.Mutant.Type
	for _, v := range s.vars[1:] {
		if v.in.Mutant.Type != t {
			return "", false
		}
	}

	return t, true
}

// binary prepares a site for a binary expression.
func (b *builder) binary(s *site, n *ast.BinaryExpr) string {
	if b.isConst(n) {
		return "constant expression"
	}

	typ, ok := uniformType(s)
	if !ok {
		return "mutants of different kinds at one expression"
	}

	s.orig = n.Op

	for i := range s.vars {
		v := &s.vars[i]
		if v.in.Mutant.Original != n.Op.String() {
			return reasonOperatorDiffers
		}

		v.tok = tokenOf(v.in.Mutant.Mutated)
	}

	switch typ {
	case typeArithBinary:
		return b.arith(s, n)
	case typeBitBinary:
		return b.bitwise(s, n)
	case typeCondBinary:
		return b.compare(s, n)
	case typeLogicBinary:
		return b.logical(s, n)
	}

	return "unsupported mutant type " + typ
}

// arith prepares a site for + - * / %.
func (b *builder) arith(s *site, n *ast.BinaryExpr) string {
	kind := numKind(b.typeOf(n))
	if kind == 0 {
		return "operands are not of a plain numeric type"
	}

	if _, ok := opName(n.Op); !ok || n.Op > token.REM {
		return reasonUnsupportedOperator
	}

	for _, v := range s.vars {
		if v.tok < token.ADD || v.tok > token.REM {
			return reasonUnsupportedOperator
		}

		if v.tok == token.REM && kind != kindInteger {
			return "remainder of a non-integer"
		}
	}

	s.form = formArith
	s.fn = rtAlias + ".ArithI"

	if kind != kindInteger {
		s.fn = rtAlias + ".ArithN"
	}

	return ""
}

// bitwise prepares a site for & | ^ &^ << >>.
func (b *builder) bitwise(s *site, n *ast.BinaryExpr) string {
	t := b.typeOf(n)
	if numKind(t) != kindInteger {
		return "operands are not of a plain integer type"
	}

	shift := n.Op == token.SHL || n.Op == token.SHR

	for _, v := range s.vars {
		if (v.tok == token.SHL || v.tok == token.SHR) != shift {
			return reasonUnsupportedOperator
		}

		if _, ok := opName(v.tok); !ok {
			return reasonUnsupportedOperator
		}
	}

	if !shift {
		s.form = formBit
		s.fn = rtAlias + ".Bit"

		return ""
	}

	name, ok := b.typeText(s.file, t)
	if !ok {
		return "the type of the shifted operand cannot be written"
	}

	s.form = formShift
	s.fn = rtAlias + ".Shift[" + name + "]"

	return ""
}

// compare prepares a site for == != < <= > >=.
func (b *builder) compare(s *site, n *ast.BinaryExpr) string {
	if len(s.vars) == 1 {
		v := s.vars[0]
		if (n.Op == token.EQL && v.tok == token.NEQ) || (n.Op == token.NEQ && v.tok == token.EQL) {
			// Negating a comparison needs no operand type, so it also covers
			// comparisons with nil.
			s.form = formCmpXor

			return ""
		}
	}

	if onlyForced(s) {
		// The comparison stays as it is, behind the check that forces it; it
		// needs no operand type.
		s.form = formForce

		return ""
	}

	t := b.typeOf(n.X)
	if isUntyped(t) {
		t = b.typeOf(n.Y)
	}

	if t == nil || isUntyped(t) {
		return "the operand type is unknown"
	}

	if _, isParam := types.Unalias(t).(*types.TypeParam); isParam {
		return "operands of a type parameter type"
	}

	ordered := false
	if basic, ok := t.Underlying().(*types.Basic); ok && basic.Info()&types.IsOrdered != 0 {
		ordered = true
	}

	for _, v := range s.vars {
		if v.forces() {
			continue
		}

		switch v.tok {
		case token.EQL, token.NEQ:
		case token.LSS, token.LEQ, token.GTR, token.GEQ:
			if !ordered {
				return "ordering of a type that is not ordered"
			}
		default:
			return reasonUnsupportedOperator
		}
	}

	s.form = formCmp
	s.fn = rtAlias + ".CmpE"

	if ordered {
		s.fn = rtAlias + ".CmpO"
	}

	return ""
}

// logical prepares a site for && and ||.
func (b *builder) logical(s *site, n *ast.BinaryExpr) string {
	// The rewritten form yields an untyped bool, which would silently change
	// the type of an expression of a named boolean type.
	plain := isPlainBool(b.typeOf(n)) && isPlainBool(b.typeOf(n.X)) && isPlainBool(b.typeOf(n.Y))

	if len(s.vars) == 1 {
		// || for && and && for ||: the replacement of all mutants.
		switch v := s.vars[0]; {
		case n.Op == token.LAND && v.tok == token.LOR:
			s.form = formAnd
		case n.Op == token.LOR && v.tok == token.LAND:
			s.form = formOr
		}

		if s.form == formAnd || s.form == formOr {
			if !plain {
				return "operands are not of type bool"
			}

			return ""
		}
	}

	// The constant, and the comparison that stands for the operator.
	forced, cmp := litFalse, token.EQL
	if n.Op == token.LOR {
		forced, cmp = litTrue, token.NEQ
	}

	for _, v := range s.vars {
		switch m := v.in.Mutant.Mutated; {
		case m == litLeft, m == litRight, m == forced, v.tok == cmp:
		default:
			return reasonUnsupportedOperator
		}
	}

	s.form = formLogic

	if !plain {
		return "operands are not of type bool"
	}

	return ""
}

// unary prepares a site for !x and -x.
func (b *builder) unary(s *site, n *ast.UnaryExpr) string {
	if b.isConst(n) {
		return "constant expression"
	}

	typ, ok := uniformType(s)
	if !ok || len(s.vars) != 1 {
		return "more than one mutant at an expression"
	}

	switch {
	case typ == typeLogicNot && n.Op == token.NOT:
		if !isPlainBool(b.typeOf(n)) || !isPlainBool(b.typeOf(n.X)) {
			return "operand is not of type bool"
		}

		s.form = formNot
	case typ == typeInvertNeg && n.Op == token.SUB:
		if numKind(b.typeOf(n)) == 0 {
			return "operand is not of a plain numeric type"
		}

		s.form = formNeg
	default:
		return "unsupported mutant type " + typ
	}

	return ""
}

// assign prepares a site for a compound assignment.
func (b *builder) assign(s *site, n *ast.AssignStmt, nc nodeContext) string {
	if reason := s.place(nc); reason != "" {
		return reason
	}

	if reason := s.takeRemoval(typeAssignRemoval); reason != "" {
		return reason
	}

	if s.rm != nil && n.Tok == token.DEFINE {
		return "a short variable declaration cannot be removed"
	}

	if len(s.vars) == 0 {
		s.form = formPlain

		return ""
	}

	if len(n.Lhs) != 1 || len(n.Rhs) != 1 || n.Tok == token.ASSIGN || n.Tok == token.DEFINE {
		return "not a compound assignment"
	}

	for i := range s.vars {
		v := &s.vars[i]

		switch v.in.Mutant.Type {
		case typeArithAssign, typeBitAssign, typeSelfAssign:
		default:
			return "unsupported mutant type " + v.in.Mutant.Type
		}

		if v.in.Mutant.Original != n.Tok.String() {
			return reasonOperatorDiffers
		}

		tok := tokenOf(v.in.Mutant.Mutated)
		if tok == token.ILLEGAL {
			return "unknown operator " + v.in.Mutant.Mutated
		}

		v.text = tok.String()
	}

	s.form = formAssign
	s.orig = n.Tok

	return ""
}

// incDec prepares a site for x++ and x--.
func (b *builder) incDec(s *site, n *ast.IncDecStmt, nc nodeContext) string {
	if reason := s.place(nc); reason != "" {
		return reason
	}

	if reason := s.takeRemoval(typeStmtRemoval); reason != "" {
		return reason
	}

	if len(s.vars) == 0 {
		s.form = formPlain

		return ""
	}

	if len(s.vars) != 1 || s.vars[0].in.Mutant.Type != typeArithIncDec {
		return reasonUnsupportedMutant
	}

	v := &s.vars[0]
	if v.in.Mutant.Original != n.Tok.String() {
		return reasonOperatorDiffers
	}

	tok := tokenOf(v.in.Mutant.Mutated)
	if (tok != token.INC && tok != token.DEC) || tok == n.Tok {
		return reasonUnsupportedOperator
	}

	v.text = tok.String()
	s.form = formIncDec
	s.orig = n.Tok

	return ""
}

// cond prepares a site that forces an if or for condition to true or false.
func (b *builder) cond(s *site, cond ast.Expr, typ string, f form) string {
	if cond == nil {
		return "no condition"
	}

	for i := range s.vars {
		v := &s.vars[i]
		if v.in.Mutant.Type != typ {
			return "unsupported mutant type " + v.in.Mutant.Type
		}

		if m := v.in.Mutant.Mutated; m != litTrue && m != litFalse {
			return "unsupported replacement " + m
		}
	}

	s.form = f

	return ""
}

// branch prepares a site for a break or continue.
func (b *builder) branch(s *site, n *ast.BranchStmt, nc nodeContext) string {
	if !nc.inStmtList {
		return reasonNotInBlock
	}

	if n.Label != nil || (n.Tok != token.BREAK && n.Tok != token.CONTINUE) {
		return "not a plain break or continue"
	}

	if len(s.vars) != 1 || s.vars[0].in.Mutant.Type != typeBreakCont {
		return reasonUnsupportedMutant
	}

	v := &s.vars[0]
	if v.in.Mutant.Original != n.Tok.String() {
		return "the keyword differs from the mutant"
	}

	v.text = v.in.Mutant.Mutated
	if v.text != "break" && v.text != "continue" || v.text == n.Tok.String() {
		return "unsupported replacement " + v.text
	}

	s.form = formBranch
	s.orig = n.Tok

	return ""
}

// returns prepares a site for the results of a return statement: returned
// errors become nil, and literal results become their mutated value. A result
// that cannot be switched is left to the overlay without giving up the others.
func (b *builder) returns(s *site, n *ast.ReturnStmt, nc nodeContext) string {
	seen := make(map[int]bool, len(s.vars))

	var kept []variant

	first := ""

	for _, v := range s.vars {
		reason := b.result(s.file, &v, n, nc, seen)
		if reason == "" {
			kept = append(kept, v)

			continue
		}

		if first == "" {
			first = reason
		}

		s.rejected = append(s.rejected, rejection{in: v.in, reason: reason})
	}

	if len(kept) == 0 {
		s.rejected = nil

		return first
	}

	s.vars = kept
	s.form = formReturn

	return ""
}

// result prepares v, a mutant of one result of n.
func (b *builder) result(fi *fileInfo, v *variant, n *ast.ReturnStmt, nc nodeContext, seen map[int]bool) string {
	m := v.in.Mutant

	if m.Operand < 0 || m.Operand >= len(n.Results) || seen[m.Operand] {
		return "the result is not there"
	}

	seen[m.Operand] = true

	expr := n.Results[m.Operand]

	switch m.Type {
	case typeErrorNilify:
		ident, ok := expr.(*ast.Ident)
		if !ok || ident.Name != m.Original {
			return "the result is not the named identifier"
		}

		if t := b.typeOf(ident); t == nil || !types.Identical(t, types.Universe.Lookup(universeErrorStr).Type()) {
			return "the result is not of type error"
		}
	case typeReturnZero:
		lit, ok := expr.(*ast.BasicLit)
		if !ok || lit.Value != m.Original {
			return "the result is not the literal"
		}

		if lit.Kind == token.FLOAT && b.resultIsInterface(nc, len(n.Results), m.Operand) {
			// 0 would be an int where the float was.
			return "a float literal returned as an interface"
		}

		return b.setLiteral(fi, v, lit)
	case typeReturnBool:
		ident, ok := expr.(*ast.Ident)
		if !ok || ident.Name != m.Original || (m.Original != litTrue && m.Original != litFalse) {
			return "the result is not the boolean literal"
		}

		if c, ok := b.pkg.Info.Uses[ident].(*types.Const); !ok || c.Parent() != types.Universe {
			return "true or false is redefined"
		}

		v.text = m.Mutated
	default:
		return "unsupported mutant type " + m.Type
	}

	return ""
}

// resultIsInterface reports whether result i of the return statement, which has
// n results, is returned as an interface value.
func (b *builder) resultIsInterface(nc nodeContext, n, i int) bool {
	for k := range nc.parents {
		var sig types.Type

		switch f := nc.ancestor(k).(type) {
		case *ast.FuncLit:
			sig = b.typeOf(f)
		case *ast.FuncDecl:
			if obj := b.pkg.Info.Defs[f.Name]; obj != nil {
				sig = obj.Type()
			}
		default:
			continue
		}

		sg, ok := sig.(*types.Signature)
		if !ok || sg.Results().Len() != n {
			return true
		}

		return types.IsInterface(sg.Results().At(i).Type())
	}

	return true
}

// typeOf returns the type go/types recorded for e, or nil.
func (b *builder) typeOf(e ast.Expr) types.Type {
	tv, ok := b.pkg.Info.Types[e]
	if !ok {
		return nil
	}

	return tv.Type
}

// isConst reports whether e is a constant expression, which cannot be replaced
// by a call.
func (b *builder) isConst(e ast.Expr) bool {
	tv, ok := b.pkg.Info.Types[e]

	return !ok || tv.Value != nil
}

const (
	kindInteger = 1
	kindOther   = 2
)

// numKind classifies t as an integer type (kindInteger), a floating-point or
// complex type (kindOther), or neither (0). Type parameters and untyped
// values are neither.
func numKind(t types.Type) int {
	if t == nil {
		return 0
	}

	basic, ok := t.Underlying().(*types.Basic)
	if !ok {
		return 0
	}

	switch info := basic.Info(); {
	case info&types.IsUntyped != 0:
		return 0
	case info&types.IsInteger != 0:
		return kindInteger
	case info&(types.IsFloat|types.IsComplex) != 0:
		return kindOther
	}

	return 0
}

// isUntyped reports whether t is an untyped basic type, nil included.
func isUntyped(t types.Type) bool {
	basic, ok := t.(*types.Basic)

	return ok && basic.Info()&types.IsUntyped != 0
}

// isPlainBool reports whether t is bool or untyped bool, but not a named type
// whose underlying type is bool.
func isPlainBool(t types.Type) bool {
	basic, ok := t.(*types.Basic)

	return ok && basic.Info()&types.IsBoolean != 0
}

// tokenOf returns the operator spelled s, or token.ILLEGAL.
func tokenOf(s string) token.Token {
	for tok := token.ADD; tok <= token.TILDE; tok++ {
		if tok.String() == s {
			return tok
		}
	}

	return token.ILLEGAL
}

// typeText writes t as it can be named in file fi, for use as a type argument.
// It reports false for the types it cannot name: unexported types of other
// packages, types declared inside functions, instantiated generic types and
// types of packages the file does not import.
func (b *builder) typeText(fi *fileInfo, t types.Type) (string, bool) {
	switch t := types.Unalias(t).(type) {
	case *types.Basic:
		if t.Info()&types.IsUntyped != 0 || t.Kind() == types.UnsafePointer {
			return "", false
		}

		return t.Name(), true
	case *types.Named:
		obj := t.Obj()
		if t.TypeArgs().Len() > 0 || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
			return "", false
		}

		if obj.Pkg() == b.pkg.Types {
			return obj.Name(), true
		}

		if !obj.Exported() {
			return "", false
		}

		for _, imp := range fi.ast.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil || path != obj.Pkg().Path() {
				continue
			}

			switch {
			case imp.Name == nil:
				return obj.Pkg().Name() + "." + obj.Name(), true
			case imp.Name.Name == "_":
				return "", false
			case imp.Name.Name == ".":
				return obj.Name(), true
			default:
				return imp.Name.Name + "." + obj.Name(), true
			}
		}
	}

	return "", false
}
