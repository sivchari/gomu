package mutation

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"slices"
)

// The rules that leave a mutant out. Each holds for every program it matches:
// the mutant cannot be told apart from the original, or a mutant that is kept
// cannot be killed without also killing it.
const (
	// ruleEquivalentComparison drops a comparison with a constant that gives
	// the same result as the original for every value the other operand can
	// have, such as len(x) <= 0 for len(x) == 0.
	ruleEquivalentComparison = "equivalent_comparison"
	// ruleRepeatedComparison drops a comparison with a constant that gives the
	// same results as another mutant of it, such as x < 11 and x <= 10.
	ruleRepeatedComparison = "repeated_comparison"
	// ruleEmptiedIf drops forcing the condition of an if without else to false
	// where its body is emptied by another mutant: a test that notices the
	// missing body notices the false condition too.
	ruleEmptiedIf = "false_if_condition"
	// ruleSameValue drops replacing a returned literal by the zero value it
	// already is, such as 0x0 by 0.
	ruleSameValue = "same_value"
	// ruleExclusiveOperands drops || made != where both operands cannot hold,
	// and && made == where both cannot fail: c == 'a' || c == 'b'.
	ruleExclusiveOperands = "exclusive_operands"
	// ruleCountingLoop drops < made != in a loop whose counter cannot step
	// over its bound, as in for i := 0; i < len(s); i++.
	ruleCountingLoop = "counting_loop"
	// ruleDisjointBits drops | and ^ exchanged where the operands share no bit.
	ruleDisjointBits = "disjoint_bits"
	// ruleIdentityOperand drops an operator exchanged for one that gives the
	// same result with its constant operand, such as x*1 and x/1.
	ruleIdentityOperand = "identity_operand"
	// ruleUnobserved drops a change to what is never read: the index of
	// "_ = array[i]" and the end of a slice of which only the start is used.
	ruleUnobserved = "unobserved"
	// ruleSameArgument drops an argument of the standard library changed into
	// one that is documented or known to mean the same.
	ruleSameArgument = "same_argument"
	// ruleRepeatedTableValue drops the mutants of a number that repeats in an
	// array or slice literal, except at its first place. Unlike the others it
	// is a judgement: the later places are killable, by the same kind of test.
	ruleRepeatedTableValue = "repeated_table_value"
)

// skipper decides which mutants of one file are left out.
type skipper struct {
	info   *types.Info
	file   *ast.File
	parent map[ast.Node]ast.Node
	reads  map[types.Object][]token.Pos
	writes map[types.Object][]ast.Node
	params map[types.Object]bool
}

// newSkipper returns the skipper of file, or nil without type information, in
// which case no mutant is left out.
func newSkipper(file *ast.File, info *types.Info) *skipper {
	if file == nil || info == nil {
		return nil
	}

	s := &skipper{info: info, file: file, parent: make(map[ast.Node]ast.Node)}

	var stack []ast.Node

	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]

			return true
		}

		if len(stack) > 0 {
			s.parent[n] = stack[len(stack)-1]
		}

		stack = append(stack, n)

		return true
	})

	return s
}

// rule returns the name of the rule that leaves out mutant m of node, or "".
// It is safe to call on a nil skipper.
func (s *skipper) rule(node ast.Node, m Mutant) string {
	if s == nil {
		return ""
	}

	switch m.Type {
	case conditionalBinaryType:
		return s.conditionalRule(node, m)
	case boundaryValueType:
		return s.literalRule(node, m)
	case logicalBinaryType:
		return s.logicalRule(node, m)
	case arithmeticBinaryType, bitwiseBinaryType:
		return s.operatorRule(node, m)
	case bitwiseAssignType:
		return s.bitwiseAssignRule(node, m)
	case assignmentRemovalType:
		if stmt, ok := node.(*ast.AssignStmt); ok && s.isArrayProbe(stmt) {
			return ruleUnobserved
		}
	case branchConditionType:
		return s.branchRule(node, m)
	case loopConditionType:
		if stmt, ok := node.(*ast.ForStmt); ok {
			return s.forcedRule(stmt.Cond, m.Mutated)
		}
	case returnZeroValueType:
		if isZeroLiteral(m.Original) {
			return ruleSameValue
		}
	}

	return ""
}

// isZeroLiteral reports whether the literal s is the number zero or the empty
// string.
func isZeroLiteral(s string) bool {
	for _, kind := range []token.Token{token.INT, token.FLOAT, token.STRING} {
		v := constant.MakeFromLiteral(s, kind, 0)

		switch v.Kind() {
		case constant.String:
			return constant.StringVal(v) == ""
		case constant.Int, constant.Float:
			return constant.Sign(v) == 0
		case constant.Unknown, constant.Bool, constant.Complex:
		}
	}

	return false
}

func (s *skipper) conditionalRule(node ast.Node, m Mutant) string {
	expr, ok := node.(*ast.BinaryExpr)
	if !ok {
		return ""
	}

	stmt, isCondition := s.conditionOf(expr)

	if isBoolConst(m.Mutated) {
		if rule := s.forcedRule(expr, m.Mutated); rule != "" {
			return rule
		}

		if isCondition && m.Mutated == boolFalse && s.emptiedInstead(stmt) {
			return ruleEmptiedIf
		}

		return ""
	}

	if m.Mutated == token.NEQ.String() && s.isCountingLoop(expr) {
		return ruleCountingLoop
	}

	c, ok := s.comparisonOf(expr)
	if !ok {
		return ""
	}

	mask := c.truth(c.normalize(stringToToken(m.Mutated)), c.value)
	if mask == c.original() {
		return ruleEquivalentComparison
	}

	// Of two operators with the same results, the first is kept.
	for _, other := range defaultConditionals(expr.Op) {
		if other == m.Mutated {
			break
		}

		if !isBoolConst(other) && c.truth(c.normalize(stringToToken(other)), c.value) == mask {
			return ruleRepeatedComparison
		}
	}

	// A comparison that never holds skips the body as an emptied one does.
	if isCondition && mask == 0 && s.canEmpty(stmt) {
		return ruleEmptiedIf
	}

	return ""
}

// forcedRule is the rule for replacing the comparison cond by the constant
// forced.
//
// The constant does not evaluate the operands, so it stands for another program
// only where evaluating them does nothing.
func (s *skipper) forcedRule(cond ast.Expr, forced string) string {
	expr, ok := ast.Unparen(cond).(*ast.BinaryExpr)
	if !ok {
		return ""
	}

	c, ok := s.comparisonOf(expr)
	if !ok || !s.callFree(expr) {
		return ""
	}

	mask := c.constantMask(forced)
	if mask == c.original() {
		return ruleEquivalentComparison
	}

	// An operator with the same results evaluates the operands, so it is the
	// one that is kept.
	for _, other := range defaultConditionals(expr.Op) {
		if !isBoolConst(other) && c.truth(c.normalize(stringToToken(other)), c.value) == mask {
			return ruleRepeatedComparison
		}
	}

	return ""
}

// literalRule is the rule for shifting an integer literal by one.
func (s *skipper) literalRule(node ast.Node, m Mutant) string {
	lit, ok := node.(*ast.BasicLit)
	if !ok {
		return ""
	}

	from, okFrom := parseIntLit(m.Original)
	to, okTo := parseIntLit(m.Mutated)

	if !okFrom || !okTo {
		return ""
	}

	switch {
	case s.inArrayProbe(lit) || to > from && s.isUnreadEnd(lit, to):
		return ruleUnobserved
	case s.isSameArgument(lit, from, to):
		return ruleSameArgument
	case s.isRepeatedInTable(lit, from):
		return ruleRepeatedTableValue
	default:
		return s.boundaryRule(lit, to)
	}
}

// boundaryRule is the rule for shifting an integer literal that is compared
// with a value to to.
func (s *skipper) boundaryRule(lit *ast.BasicLit, to uint64) string {
	child, parent := s.outer(lit)

	expr, ok := parent.(*ast.BinaryExpr)
	if !ok {
		return ""
	}

	c, ok := s.comparisonOf(expr)
	if !ok || ast.Node(c.constantExpr) != child {
		return ""
	}

	mask := c.truth(c.op, constant.MakeUint64(to))
	if mask == c.original() {
		return ruleEquivalentComparison
	}

	for _, other := range defaultConditionals(expr.Op) {
		if isBoolConst(other) {
			// A constant that leaves a variable unused does not compile.
			if c.constantMask(other) == mask && s.callFree(expr) && s.compilesWithout(expr) {
				return ruleRepeatedComparison
			}
		} else if c.truth(c.normalize(stringToToken(other)), c.value) == mask {
			return ruleRepeatedComparison
		}
	}

	if stmt, ok := s.conditionOf(expr); ok && mask == 0 && s.canEmpty(stmt) {
		return ruleEmptiedIf
	}

	return ""
}

func (s *skipper) branchRule(node ast.Node, m Mutant) string {
	stmt, ok := node.(*ast.IfStmt)
	if !ok {
		return ""
	}

	if rule := s.forcedRule(stmt.Cond, m.Mutated); rule != "" {
		return rule
	}

	if m.Mutated == boolFalse && s.emptiedInstead(stmt) {
		return ruleEmptiedIf
	}

	return ""
}

// defaultConditionals is the minimal set of replacements of op between ordered
// operands, which the integers and strings compared with a constant are. It is
// what the comparisons left are chosen from: with every operator generated, no
// rule applies.
func defaultConditionals(op token.Token) []string {
	all := (&ConditionalMutator{}).getConditionalMutations(op)

	// The sets of == and != also hold the constant of unordered operands.
	switch op {
	case token.EQL:
		return slices.DeleteFunc(all, func(r string) bool { return r == boolTrue })
	case token.NEQ:
		return slices.DeleteFunc(all, func(r string) bool { return r == boolFalse })
	default:
		return all
	}
}

// outer returns n with the parentheses around it, and the node that holds
// them.
func (s *skipper) outer(n ast.Node) (child, parent ast.Node) {
	child, parent = n, s.parent[n]
	for p, ok := parent.(*ast.ParenExpr); ok; p, ok = parent.(*ast.ParenExpr) {
		child, parent = p, s.parent[p]
	}

	return child, parent
}

// conditionOf returns the if statement whose whole condition is expr.
func (s *skipper) conditionOf(expr ast.Expr) (*ast.IfStmt, bool) {
	child, parent := s.outer(expr)
	stmt, ok := parent.(*ast.IfStmt)

	return stmt, ok && ast.Node(stmt.Cond) == child
}

// canEmpty reports whether stmt has no else and its body can be emptied, which
// the empty_block mutator then does.
func (s *skipper) canEmpty(stmt *ast.IfStmt) bool {
	return stmt.Else == nil && len(stmt.Body.List) > 0 && s.compilesWithout(stmt.Body)
}

// emptiedInstead reports whether emptying the body of stmt is a mutant that a
// test cannot kill without killing the one that forces the condition to false.
//
// The two differ only in evaluating the condition. That must do nothing but
// compute, or a test could see that it did not happen. Where it panics the
// emptied body panics like the original, so it is the harder one to kill.
func (s *skipper) emptiedInstead(stmt *ast.IfStmt) bool {
	return s.canEmpty(stmt) && s.callFree(stmt.Cond)
}

// callFree reports whether evaluating e calls nothing but len, cap, min, max and
// conversions, and receives from no channel.
func (s *skipper) callFree(e ast.Expr) bool {
	free := true

	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if tv, ok := s.info.Types[n.Fun]; ok && tv.IsType() {
				return true
			}

			if !s.isBuiltin(n, "len", "cap", "min", "max") {
				free = false
			}
		case *ast.UnaryExpr:
			if n.Op == token.ARROW {
				free = false
			}
		}

		return free
	})

	return free
}

// isBuiltin reports whether call invokes one of the named builtin functions.
func (s *skipper) isBuiltin(call *ast.CallExpr, names ...string) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok {
		return false
	}

	b, ok := s.info.Uses[id].(*types.Builtin)

	return ok && slices.Contains(names, b.Name())
}

// isParam reports whether obj is a parameter, result or receiver, which may go
// unread.
func (s *skipper) isParam(obj types.Object) bool {
	if s.params == nil {
		s.params = make(map[types.Object]bool)

		ast.Inspect(s.file, func(n ast.Node) bool {
			var fields []*ast.FieldList

			switch n := n.(type) {
			case *ast.FuncDecl:
				fields = []*ast.FieldList{n.Recv}
			case *ast.FuncType:
				fields = []*ast.FieldList{n.Params, n.Results}
			}

			for _, list := range fields {
				if list == nil {
					continue
				}

				for _, field := range list.List {
					for _, name := range field.Names {
						s.params[s.info.Defs[name]] = true
					}
				}
			}

			return true
		})
	}

	return s.params[obj]
}

// compilesWithout reports whether the file still compiles with what gone holds
// taken away: every local variable and import it reads is read elsewhere, and
// it holds no label. It says false when it cannot tell.
func (s *skipper) compilesWithout(gone ast.Node) bool {
	for _, imp := range s.file.Imports {
		if imp.Name != nil && imp.Name.Name == "." {
			return false
		}
	}

	var used []types.Object

	labeled := false

	ast.Inspect(gone, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.LabeledStmt:
			labeled = true
		case *ast.Ident:
			switch obj := s.info.Uses[n].(type) {
			case *types.PkgName:
				used = append(used, obj)
			case *types.Var:
				local := !obj.IsField() && obj.Pkg() != nil && obj.Parent() != obj.Pkg().Scope()
				if local && (obj.Pos() < gone.Pos() || obj.Pos() >= gone.End()) {
					used = append(used, obj)
				}
			}
		}

		return true
	})

	if labeled {
		return false
	}

	reads := s.readsByObject()

	for _, obj := range used {
		if s.isParam(obj) {
			continue
		}

		outside := slices.ContainsFunc(reads[obj], func(pos token.Pos) bool {
			return pos < gone.Pos() || pos >= gone.End()
		})
		if !outside {
			return false
		}
	}

	return true
}

// readsByObject returns where each object is read: every use except as the
// assigned side of an assignment or range clause and as the operand of ++ and
// --, which the compiler does not count as a use of a variable.
func (s *skipper) readsByObject() map[types.Object][]token.Pos {
	if s.reads != nil {
		return s.reads
	}

	written := make(map[ast.Expr]bool)

	ast.Inspect(s.file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				written[ast.Unparen(lhs)] = true
			}
		case *ast.RangeStmt:
			written[ast.Unparen(n.Key)] = true
			written[ast.Unparen(n.Value)] = true
		case *ast.IncDecStmt:
			written[ast.Unparen(n.X)] = true
		}

		return true
	})

	s.reads = make(map[types.Object][]token.Pos)

	for id, obj := range s.info.Uses {
		if !written[id] {
			s.reads[obj] = append(s.reads[obj], id.Pos())
		}
	}

	return s.reads
}

// writesTo returns the places that change the variable obj or let it be
// changed: assignments, ++, --, range clauses and taking its address,
// explicitly or for a method with a pointer receiver.
func (s *skipper) writesTo(obj types.Object) []ast.Node {
	if s.writes != nil {
		return s.writes[obj]
	}

	s.writes = make(map[types.Object][]ast.Node)

	record := func(e ast.Expr, at ast.Node) {
		if id, ok := ast.Unparen(e).(*ast.Ident); ok {
			if obj := s.info.Uses[id]; obj != nil {
				s.writes[obj] = append(s.writes[obj], at)
			}
		}
	}

	ast.Inspect(s.file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				record(lhs, n)
			}
		case *ast.IncDecStmt:
			record(n.X, n)
		case *ast.RangeStmt:
			record(n.Key, n)
			record(n.Value, n)
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				record(n.X, n)
			}
		case *ast.SelectorExpr:
			if s.takesAddress(n) {
				record(n.X, n)
			}
		}

		return true
	})

	return s.writes[obj]
}

// takesAddress reports whether sel is a method with a pointer receiver selected
// from a value that is not a pointer.
func (s *skipper) takesAddress(sel *ast.SelectorExpr) bool {
	selection, ok := s.info.Selections[sel]
	if !ok || selection.Kind() != types.MethodVal {
		return false
	}

	sig, ok := selection.Obj().Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return false
	}

	_, wantsPointer := sig.Recv().Type().(*types.Pointer)
	_, isPointer := selection.Recv().(*types.Pointer)

	return wantsPointer && !isPointer
}

// comparison is a comparison of an integer with a constant, or of a string with
// "", read as "operand op value".
type comparison struct {
	op    token.Token
	value constant.Value
	// lo and hi bound the values the operand can have.
	lo, hi constant.Value
	// constantExpr is the constant side as written.
	constantExpr ast.Expr
	// constantLeft says that the constant is written on the left.
	constantLeft bool
}

// comparisonOf returns expr as a comparison of a non-constant integer with a
// constant, or false when it is not one.
func (s *skipper) comparisonOf(expr *ast.BinaryExpr) (comparison, bool) {
	switch expr.Op {
	case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
	default:
		return comparison{}, false
	}

	left, right := s.info.Types[expr.X].Value, s.info.Types[expr.Y].Value
	if (left == nil) == (right == nil) {
		return comparison{}, false
	}

	c := comparison{constantExpr: expr.Y, value: right, constantLeft: left != nil}

	operand := expr.X
	if c.constantLeft {
		operand, c.constantExpr, c.value = expr.Y, expr.X, left
	}

	c.op = c.normalize(expr.Op)

	if c.value.Kind() == constant.String {
		// "" is the least string; any other constant has strings on both sides.
		c.lo = constant.MakeString("")

		return c, constant.StringVal(c.value) == ""
	}

	var ok bool

	c.value = constant.ToInt(c.value)
	c.lo, c.hi, ok = s.rangeOf(operand)

	return c, ok && c.value.Kind() == constant.Int
}

// rangeOf returns the least and greatest value of the integer expression e:
// those of its type, narrowed by the bits it can have, and no less than zero
// for a length, a capacity and the index of a range clause.
func (s *skipper) rangeOf(e ast.Expr) (lo, hi constant.Value, ok bool) {
	width, signed, ok := s.width(e)
	if !ok {
		return nil, nil, false
	}

	lo, hi = constant.MakeInt64(0), constant.MakeUint64(math.MaxUint64>>(64-width))

	if signed {
		hi = constant.MakeInt64(math.MaxInt64 >> (64 - width))
		lo = constant.MakeInt64(math.MinInt64 >> (64 - width))

		if s.isNatural(e) {
			lo = constant.MakeInt64(0)
		}
	}

	// A value with no more than these bits is at most their number. More than
	// 31 are not relied on: int may be that narrow, and then they reach its sign.
	if bits := s.bits(e); bits <= math.MaxInt32 {
		lo = constant.MakeInt64(0)

		if most := constant.MakeUint64(bits); constant.Compare(most, token.LSS, hi) {
			hi = most
		}
	}

	return lo, hi, true
}

// width returns the size in bits of the integer type of e, taking int, uint and
// uintptr for 64, and whether it is signed.
func (s *skipper) width(e ast.Expr) (width int, signed, ok bool) {
	t := s.info.Types[e].Type
	if t == nil {
		return 0, false, false
	}

	basic, ok := t.Underlying().(*types.Basic)
	if !ok || basic.Info()&types.IsInteger == 0 || basic.Info()&types.IsUntyped != 0 {
		return 0, false, false
	}

	width = 64

	switch basic.Kind() {
	case types.Int8, types.Uint8:
		width = 8
	case types.Int16, types.Uint16:
		width = 16
	case types.Int32, types.Uint32:
		width = 32
	default:
	}

	return width, basic.Info()&types.IsUnsigned == 0, true
}

// isNatural reports whether e is a length, a capacity or the index of a range
// clause that nothing else writes, none of which is negative.
func (s *skipper) isNatural(e ast.Expr) bool {
	switch e := ast.Unparen(e).(type) {
	case *ast.CallExpr:
		return s.isBuiltin(e, "len", "cap")
	case *ast.Ident:
		obj := s.info.Uses[e]
		if obj == nil || len(s.writesTo(obj)) > 0 {
			return false
		}

		natural := false

		ast.Inspect(s.file, func(n ast.Node) bool {
			if r, ok := n.(*ast.RangeStmt); ok && r.Tok == token.DEFINE {
				if key, ok := r.Key.(*ast.Ident); ok && s.info.Defs[key] == obj {
					natural = s.hasIndexKeys(r.X)
				}
			}

			return !natural
		})

		return natural
	default:
		return false
	}
}

// hasIndexKeys reports whether ranging over e gives keys that count from zero.
func (s *skipper) hasIndexKeys(e ast.Expr) bool {
	t := s.info.Types[e].Type
	if t == nil {
		return false
	}

	t = t.Underlying()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem().Underlying()
	}

	switch t := t.(type) {
	case *types.Slice, *types.Array:
		return true
	case *types.Basic:
		return t.Info()&(types.IsString|types.IsInteger) != 0
	default:
		return false
	}
}

// normalize returns op as it reads with the constant on the right.
func (c comparison) normalize(op token.Token) token.Token {
	if !c.constantLeft {
		return op
	}

	switch op {
	case token.LSS:
		return token.GTR
	case token.GTR:
		return token.LSS
	case token.LEQ:
		return token.GEQ
	case token.GEQ:
		return token.LEQ
	default:
		return op
	}
}

// points returns values of the operand that stand for all of them: between two
// neighbours of the result, no comparison with the constant or a neighbour of
// it changes what it gives.
func (c comparison) points() []constant.Value {
	if c.value.Kind() == constant.String {
		return []constant.Value{c.value, constant.MakeString("a")}
	}

	points := []constant.Value{c.lo}

	for delta := int64(-2); delta <= 2; delta++ {
		p := constant.BinaryOp(c.value, token.ADD, constant.MakeInt64(delta))
		if constant.Compare(p, token.GEQ, c.lo) && constant.Compare(p, token.LEQ, c.hi) {
			points = append(points, p)
		}
	}

	return append(points, c.hi)
}

// truth returns the results of "operand op value" over points, one bit each.
func (c comparison) truth(op token.Token, value constant.Value) uint {
	var mask uint

	for i, p := range c.points() {
		if constant.Compare(p, op, value) {
			mask |= 1 << i
		}
	}

	return mask
}

// original returns the results of the comparison as written.
func (c comparison) original() uint { return c.truth(c.op, c.value) }

// constantMask returns the results of the constant "true" or "false".
func (c comparison) constantMask(name string) uint {
	if name == boolTrue {
		return 1<<len(c.points()) - 1
	}

	return 0
}

// impossibleOrders returns which of "left < right" and "left > right" no values
// of the operands of expr give: -1 for the first, 1 for the second.
func (s *skipper) impossibleOrders(node ast.Node) []int {
	expr, ok := node.(*ast.BinaryExpr)
	if s == nil || !ok {
		return nil
	}

	c, ok := s.comparisonOf(expr)
	if !ok {
		return nil
	}

	less, greater := -1, 1
	if c.constantLeft {
		less, greater = 1, -1
	}

	var out []int

	if constant.Compare(c.value, token.LEQ, c.lo) {
		out = append(out, less)
	}

	if c.hi != nil && constant.Compare(c.value, token.GEQ, c.hi) {
		out = append(out, greater)
	}

	return out
}
