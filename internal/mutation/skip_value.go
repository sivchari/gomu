package mutation

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"slices"
)

// minRepeats is how often a number has to appear in one literal for its later
// places to be left alone.
const minRepeats = 4

// logicalRule is the rule for && made == and || made !=.
func (s *skipper) logicalRule(node ast.Node, m Mutant) string {
	expr, ok := node.(*ast.BinaryExpr)
	if !ok {
		return ""
	}

	switch {
	// a != b is a || b but where both hold.
	case expr.Op == token.LOR && m.Mutated == token.NEQ.String() && s.neverBoth(expr.X, expr.Y, false):
		return ruleExclusiveOperands
	// a == b is a && b but where both fail.
	case expr.Op == token.LAND && m.Mutated == token.EQL.String() && s.neverBoth(expr.X, expr.Y, true):
		return ruleExclusiveOperands
	default:
		return ""
	}
}

// neverBoth reports whether x and y, or with negated their negations, are
// comparisons of the same expression with constants that no value satisfies at
// once. That expression calls nothing, so evaluating y does no more than
// evaluating x already did.
func (s *skipper) neverBoth(x, y ast.Expr, negated bool) bool {
	a, okA := ast.Unparen(x).(*ast.BinaryExpr)
	b, okB := ast.Unparen(y).(*ast.BinaryExpr)

	if !okA || !okB {
		return false
	}

	opA, opB := a.Op, b.Op
	if negated {
		opA, opB = negate(opA), negate(opB)
	}

	va, vb := s.info.Types[a.Y].Value, s.info.Types[b.Y].Value
	if va == nil || vb == nil || va.Kind() != vb.Kind() || !s.callFree(a.X) || types.ExprString(a.X) != types.ExprString(b.X) {
		return false
	}

	// One value cannot be two constants.
	if opA == token.EQL && opB == token.EQL && constant.Compare(va, token.NEQ, vb) {
		return true
	}

	ca, okA := s.comparisonOf(a)
	cb, okB := s.comparisonOf(b)

	if !okA || !okB || ca.value.Kind() != constant.Int {
		return false
	}

	// Between the constants and around them, these values stand for all.
	for _, p := range append(ca.points(), cb.points()...) {
		if constant.Compare(p, opA, ca.value) && constant.Compare(p, opB, cb.value) {
			return false
		}
	}

	return true
}

// negate returns the comparison operator that holds where op does not, or
// ILLEGAL when op is not one.
func negate(op token.Token) token.Token {
	switch op {
	case token.EQL:
		return token.NEQ
	case token.NEQ:
		return token.EQL
	case token.LSS:
		return token.GEQ
	case token.GEQ:
		return token.LSS
	case token.GTR:
		return token.LEQ
	case token.LEQ:
		return token.GTR
	default:
		return token.ILLEGAL
	}
}

// isCountingLoop reports whether expr is the condition of a loop that counts up
// from a constant to a bound it cannot pass, so that i < bound and i != bound
// hold together: the counter is written by nothing but the post statement, and
// the bound is a constant a whole number of steps away, or, counting by one
// from zero, the length of a local slice or string the loop leaves alone.
func (s *skipper) isCountingLoop(expr *ast.BinaryExpr) bool {
	loop, ok := s.parent[expr].(*ast.ForStmt)
	if !ok || loop.Cond != ast.Expr(expr) || expr.Op != token.LSS {
		return false
	}

	counter, start, ok := s.loopStart(loop)
	if !ok {
		return false
	}

	if id, ok := expr.X.(*ast.Ident); !ok || s.info.Uses[id] != counter {
		return false
	}

	step, ok := s.loopStep(loop, counter)
	if !ok || slices.ContainsFunc(s.writesTo(counter), func(at ast.Node) bool { return at != ast.Node(loop.Post) }) {
		return false
	}

	if bound := s.info.Types[expr.Y].Value; bound != nil {
		distance, exact := constant.Int64Val(constant.BinaryOp(constant.ToInt(bound), token.SUB, start))

		return exact && distance >= 0 && distance%step == 0
	}

	return step == 1 && constant.Sign(start) == 0 && s.isFixedLength(expr.Y, loop)
}

// loopStart returns the counter a loop declares and the constant it starts at.
func (s *skipper) loopStart(loop *ast.ForStmt) (types.Object, constant.Value, bool) {
	init, ok := loop.Init.(*ast.AssignStmt)
	if !ok || init.Tok != token.DEFINE || len(init.Lhs) != 1 || len(init.Rhs) != 1 {
		return nil, nil, false
	}

	id, ok := init.Lhs[0].(*ast.Ident)
	value := s.info.Types[init.Rhs[0]].Value

	if !ok || s.info.Defs[id] == nil || value == nil || value.Kind() != constant.Int {
		return nil, nil, false
	}

	return s.info.Defs[id], value, true
}

// loopStep returns how much the post statement of loop adds to counter.
func (s *skipper) loopStep(loop *ast.ForStmt, counter types.Object) (int64, bool) {
	is := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)

		return ok && s.info.Uses[id] == counter
	}

	switch post := loop.Post.(type) {
	case *ast.IncDecStmt:
		return 1, post.Tok == token.INC && is(post.X)
	case *ast.AssignStmt:
		if post.Tok != token.ADD_ASSIGN || !is(post.Lhs[0]) {
			return 0, false
		}

		value := s.info.Types[post.Rhs[0]].Value
		if value == nil {
			return 0, false
		}

		step, exact := constant.Int64Val(constant.ToInt(value))

		return step, exact && step > 0
	default:
		return 0, false
	}
}

// isFixedLength reports whether e is len of a local slice or string whose
// length nothing can change while loop runs.
func (s *skipper) isFixedLength(e ast.Expr, loop *ast.ForStmt) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || !s.isBuiltin(call, "len") {
		return false
	}

	id, ok := ast.Unparen(call.Args[0]).(*ast.Ident)
	if !ok {
		return false
	}

	v, ok := s.info.Uses[id].(*types.Var)
	if !ok || v.Pkg() == nil || v.Parent() == v.Pkg().Scope() {
		return false
	}

	switch t := v.Type().Underlying().(type) {
	case *types.Slice:
	case *types.Basic:
		if t.Info()&types.IsString == 0 {
			return false
		}
	default:
		return false
	}

	return !slices.ContainsFunc(s.writesTo(v), func(at ast.Node) bool {
		if at.Pos() >= loop.Body.Pos() && at.Pos() < loop.Body.End() {
			return true
		}

		// An address, or a write inside a function literal the loop is not
		// part of, may take effect whenever the loop calls something.
		if _, ok := at.(*ast.AssignStmt); !ok {
			return true
		}

		for p := s.parent[at]; p != nil; p = s.parent[p] {
			if lit, ok := p.(*ast.FuncLit); ok && (loop.Pos() < lit.Pos() || loop.End() > lit.End()) {
				return true
			}
		}

		return false
	})
}

// operatorRule is the rule for an arithmetic or bitwise operator exchanged for
// another.
func (s *skipper) operatorRule(node ast.Node, m Mutant) string {
	expr, ok := node.(*ast.BinaryExpr)
	if !ok {
		return ""
	}

	mutated := stringToToken(m.Mutated)

	if isOrXor(expr.Op, mutated) && s.bits(expr.X)&s.bits(expr.Y) == 0 {
		return ruleDisjointBits
	}

	operand := s.info.Types[expr.Y].Value
	if operand == nil || !s.isIdentity(expr.X, mutated, operand) {
		return ""
	}

	if s.isIdentity(expr.X, expr.Op, operand) {
		return ruleIdentityOperand
	}

	// Of two operators that both give x, the first is kept.
	replacements := (&ArithmeticMutator{}).getArithmeticMutations(expr.Op)
	if m.Type == bitwiseBinaryType {
		replacements = (&BitwiseMutator{}).getBitwiseMutations(expr.Op)
	}

	for _, other := range replacements {
		if other == mutated {
			break
		}

		if s.isIdentity(expr.X, other, operand) {
			return ruleIdentityOperand
		}
	}

	return ""
}

func (s *skipper) bitwiseAssignRule(node ast.Node, m Mutant) string {
	stmt, ok := node.(*ast.AssignStmt)
	if !ok || len(stmt.Lhs) != 1 || len(stmt.Rhs) != 1 {
		return ""
	}

	if isOrXor(stmt.Tok, stringToToken(m.Mutated)) && s.bits(stmt.Lhs[0])&s.bits(stmt.Rhs[0]) == 0 {
		return ruleDisjointBits
	}

	return ""
}

// isOrXor reports whether a and b are | and ^, one each, or their assignments.
func isOrXor(a, b token.Token) bool {
	switch a {
	case token.OR:
		return b == token.XOR
	case token.XOR:
		return b == token.OR
	case token.OR_ASSIGN:
		return b == token.XOR_ASSIGN
	case token.XOR_ASSIGN:
		return b == token.OR_ASSIGN
	default:
		return false
	}
}

// isIdentity reports whether "x op value" is x for every x of the type of x.
func (s *skipper) isIdentity(x ast.Expr, op token.Token, value constant.Value) bool {
	t := s.info.Types[x].Type
	if t == nil || value.Kind() != constant.Int && value.Kind() != constant.Float {
		return false
	}

	basic, ok := t.Underlying().(*types.Basic)
	if !ok {
		return false
	}

	switch op {
	case token.MUL, token.QUO:
		return basic.Info()&types.IsNumeric != 0 && constant.Compare(value, token.EQL, constant.MakeInt64(1))
	case token.ADD, token.SUB, token.OR, token.XOR, token.AND_NOT, token.SHL, token.SHR:
		// Not for floats: -0.0 + 0 is +0.0.
		return basic.Info()&types.IsInteger != 0 && constant.Sign(value) == 0
	default:
		return false
	}
}

// bits returns the bits the integer expression e can have set, as its value
// sign-extended to 64 bits. All of them are set where nothing is known.
func (s *skipper) bits(e ast.Expr) uint64 {
	e = ast.Unparen(e)

	if value := s.info.Types[e].Value; value != nil {
		if n, exact := constant.Uint64Val(constant.ToInt(value)); exact {
			return n
		}

		return math.MaxUint64
	}

	width, signed, ok := s.width(e)
	if !ok {
		return math.MaxUint64
	}

	out := s.operandBits(e)
	if width == 64 {
		return out
	}

	low := uint64(1)<<width - 1
	if signed && out&(low^low>>1) != 0 {
		return out | ^(low >> 1)
	}

	return out & low
}

// operandBits is bits before the result is cut to the width of its type.
func (s *skipper) operandBits(e ast.Expr) uint64 {
	switch e := e.(type) {
	case *ast.BinaryExpr:
		switch e.Op {
		case token.AND:
			return s.bits(e.X) & s.bits(e.Y)
		case token.OR, token.XOR:
			return s.bits(e.X) | s.bits(e.Y)
		case token.AND_NOT:
			return s.bits(e.X)
		case token.SHL, token.SHR:
			return s.shiftedBits(e)
		default:
		}
	case *ast.CallExpr:
		if tv, ok := s.info.Types[e.Fun]; ok && tv.IsType() && len(e.Args) == 1 {
			return s.bits(e.Args[0])
		}
	}

	return math.MaxUint64
}

func (s *skipper) shiftedBits(e *ast.BinaryExpr) uint64 {
	value := s.info.Types[e.Y].Value
	if value == nil {
		return math.MaxUint64
	}

	count, exact := constant.Uint64Val(constant.ToInt(value))
	if !exact {
		return math.MaxUint64
	}

	x := s.bits(e.X)
	if e.Op == token.SHL {
		return x << count
	}

	// A value that may be negative keeps its sign when shifted right.
	if x > math.MaxInt64 {
		return math.MaxUint64
	}

	return x >> count
}

// isArrayProbe reports whether stmt is "_ = a[c]" for an array a and a
// constant c, which the compiler checks and nothing runs.
func (s *skipper) isArrayProbe(stmt *ast.AssignStmt) bool {
	if len(stmt.Lhs) != 1 || len(stmt.Rhs) != 1 {
		return false
	}

	blank, ok := stmt.Lhs[0].(*ast.Ident)
	index, isIndex := stmt.Rhs[0].(*ast.IndexExpr)

	if !ok || blank.Name != "_" || !isIndex || s.info.Types[index.Index].Value == nil {
		return false
	}

	if _, ok := ast.Unparen(index.X).(*ast.Ident); !ok {
		return false
	}

	// Not a pointer to an array, which the probe checks for nil.
	t := s.info.Types[index.X].Type
	if t == nil {
		return false
	}

	_, ok = t.Underlying().(*types.Array)

	return ok
}

// inArrayProbe reports whether lit is the index of such a statement.
func (s *skipper) inArrayProbe(lit *ast.BasicLit) bool {
	index, ok := s.parent[lit].(*ast.IndexExpr)
	if !ok || index.Index != ast.Expr(lit) {
		return false
	}

	stmt, ok := s.parent[index].(*ast.AssignStmt)

	return ok && s.isArrayProbe(stmt)
}

// arrayLength returns the length of the array, or pointer to array, e is.
func (s *skipper) arrayLength(e ast.Expr) (int64, bool) {
	t := s.info.Types[e].Type
	if t == nil {
		return 0, false
	}

	t = t.Underlying()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem().Underlying()
	}

	array, ok := t.(*types.Array)
	if !ok {
		return 0, false
	}

	return array.Len(), true
}

// isUnreadEnd reports whether lit is the end of a slice of an array, passed to
// a function of the standard library that only uses the start of it, and the
// end moved up to to stays within the array.
func (s *skipper) isUnreadEnd(lit *ast.BasicLit, to uint64) bool {
	slice, ok := s.parent[lit].(*ast.SliceExpr)
	if !ok || slice.High != ast.Expr(lit) || slice.Slice3 {
		return false
	}

	length, ok := s.arrayLength(slice.X)
	if !ok || length < 0 || to > uint64(length) {
		return false
	}

	call, ok := s.parent[slice].(*ast.CallExpr)
	if !ok || len(call.Args) == 0 || call.Args[0] != ast.Expr(slice) {
		return false
	}

	selector, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return false
	}

	switch s.funcName(call) {
	// Encode writes two bytes for each of the source and no more.
	case "encoding/hex.Encode":
		return true
	case "encoding/binary.Uint16", "encoding/binary.Uint32", "encoding/binary.Uint64",
		"encoding/binary.PutUint16", "encoding/binary.PutUint32", "encoding/binary.PutUint64":
		// Another ByteOrder might read the whole slice.
		order, ok := ast.Unparen(selector.X).(*ast.SelectorExpr)
		if !ok {
			return false
		}

		v, ok := s.info.Uses[order.Sel].(*types.Var)

		return ok && v.Pkg() != nil && v.Pkg().Path() == "encoding/binary"
	default:
		return false
	}
}

// funcName returns the import path and name of the function or method call
// invokes, as "strconv.ParseFloat", or "" when it is not one that is declared.
func (s *skipper) funcName(call *ast.CallExpr) string {
	var id *ast.Ident

	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.SelectorExpr:
		id = f.Sel
	case *ast.Ident:
		id = f
	default:
		return ""
	}

	fn, ok := s.info.Uses[id].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return ""
	}

	return fn.Pkg().Path() + "." + fn.Name()
}

// isSameArgument reports whether shifting lit from from to to gives a function
// of the standard library an argument that means what the old one did: any
// bitSize of ParseFloat but 32 is 64, and any negative precision of
// FormatFloat and count of SplitN and Replace is -1.
func (s *skipper) isSameArgument(lit *ast.BasicLit, from, to uint64) bool {
	child, parent := s.outer(lit)

	negative := false
	if unary, ok := parent.(*ast.UnaryExpr); ok && unary.Op == token.SUB {
		negative = true
		child, parent = s.outer(unary)
	}

	call, ok := parent.(*ast.CallExpr)
	if !ok {
		return false
	}

	arg := slices.IndexFunc(call.Args, func(a ast.Expr) bool { return ast.Node(a) == child })
	stillNegative := negative && from > 0 && to > 0

	switch s.funcName(call) {
	case "strconv.ParseFloat":
		return arg == 1 && !negative && from != 32 && to != 32
	case "strconv.FormatFloat":
		return arg == 2 && stillNegative
	case "strconv.AppendFloat":
		return arg == 3 && stillNegative
	case "strings.SplitN", "strings.SplitAfterN", "bytes.SplitN", "bytes.SplitAfterN":
		return arg == 2 && stillNegative
	case "strings.Replace", "bytes.Replace":
		return arg == 3 && stillNegative
	default:
		return false
	}
}

// isRepeatedInTable reports whether lit is an element of an array or slice
// literal that holds its value minRepeats times or more, and not the first that
// does.
func (s *skipper) isRepeatedInTable(lit *ast.BasicLit, value uint64) bool {
	parent := s.parent[lit]

	element := ast.Expr(lit)
	if kv, ok := parent.(*ast.KeyValueExpr); ok && kv.Value == element {
		element, parent = kv, s.parent[kv]
	}

	table, ok := parent.(*ast.CompositeLit)
	if !ok {
		return false
	}

	if t := s.info.Types[table].Type; t == nil {
		return false
	} else if _, isMap := t.Underlying().(*types.Map); isMap {
		return false
	} else if _, isStruct := t.Underlying().(*types.Struct); isStruct {
		return false
	}

	count, first := 0, ast.Expr(nil)

	for _, e := range table.Elts {
		v := e
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			v = kv.Value
		}

		other, ok := v.(*ast.BasicLit)
		if !ok || other.Kind != token.INT {
			continue
		}

		if n, ok := parseIntLit(other.Value); ok && n == value {
			count++

			if first == nil {
				first = e
			}
		}
	}

	return count >= minRepeats && first != element
}
