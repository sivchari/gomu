package mutation

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"slices"
)

// comparisonBounds estimates operand ranges for survivor hints.
type comparisonBounds struct {
	info   *types.Info
	file   *ast.File
	writes map[types.Object][]ast.Node
}

func (s *comparisonBounds) isBuiltin(call *ast.CallExpr, names ...string) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok {
		return false
	}

	b, ok := s.info.Uses[id].(*types.Builtin)

	return ok && slices.Contains(names, b.Name())
}

// writesTo returns the places that change the variable obj or let it be
// changed: assignments, ++, --, range clauses and taking its address,
// explicitly or for a method with a pointer receiver.
func (s *comparisonBounds) writesTo(obj types.Object) []ast.Node {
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
func (s *comparisonBounds) takesAddress(sel *ast.SelectorExpr) bool {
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
	value constant.Value
	// lo and hi bound the values the operand can have.
	lo, hi constant.Value
	// constantLeft says that the constant is written on the left.
	constantLeft bool
}

// comparisonOf returns expr as a comparison of a non-constant integer with a
// constant, or false when it is not one.
func (s *comparisonBounds) comparisonOf(expr *ast.BinaryExpr) (comparison, bool) {
	switch expr.Op {
	case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
	default:
		return comparison{}, false
	}

	left, right := s.info.Types[expr.X].Value, s.info.Types[expr.Y].Value
	if (left == nil) == (right == nil) {
		return comparison{}, false
	}

	c := comparison{value: right, constantLeft: left != nil}

	operand := expr.X
	if c.constantLeft {
		operand, c.value = expr.Y, left
	}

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
func (s *comparisonBounds) rangeOf(e ast.Expr) (lo, hi constant.Value, ok bool) {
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
func (s *comparisonBounds) width(e ast.Expr) (width int, signed, ok bool) {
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
func (s *comparisonBounds) isNatural(e ast.Expr) bool {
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
func (s *comparisonBounds) hasIndexKeys(e ast.Expr) bool {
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

// impossibleOrders returns which of "left < right" and "left > right" no values
// of the operands of expr give: -1 for the first, 1 for the second.
func (s *comparisonBounds) impossibleOrders(node ast.Node) []int {
	expr, ok := node.(*ast.BinaryExpr)
	if s.info == nil || !ok {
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

// bits returns the bits the integer expression e can have set, as its value
// sign-extended to 64 bits. All of them are set where nothing is known.
func (s *comparisonBounds) bits(e ast.Expr) uint64 {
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
func (s *comparisonBounds) operandBits(e ast.Expr) uint64 {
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

func (s *comparisonBounds) shiftedBits(e *ast.BinaryExpr) uint64 {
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
