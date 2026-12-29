package mutation

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
)

// comparisonBounds estimates operand ranges for survivor hints.
type comparisonBounds struct {
	info *types.Info
}

// impossibleOrders returns the relative order ruled out by a comparison
// against a constant, if the other operand has a known lower or upper bound.
func (s *comparisonBounds) impossibleOrders(node ast.Node) []int {
	expr, ok := node.(*ast.BinaryExpr)
	if s.info == nil || !ok {
		return nil
	}

	left, right := s.info.Types[expr.X].Value, s.info.Types[expr.Y].Value
	if (left == nil) == (right == nil) {
		return nil
	}

	operand, value := expr.X, right
	less, greater := -1, 1

	if left != nil {
		operand, value = expr.Y, left
		less, greater = greater, less
	}

	t := s.info.TypeOf(operand)
	if t == nil {
		return nil
	}

	basic, ok := t.Underlying().(*types.Basic)
	if !ok {
		return nil
	}

	if value.Kind() == constant.String {
		if basic.Info()&types.IsString != 0 && constant.StringVal(value) == "" {
			return []int{less}
		}

		return nil
	}

	value = constant.ToInt(value)
	if value.Kind() != constant.Int || basic.Info()&types.IsInteger == 0 {
		return nil
	}

	lo, hi := s.integerBounds(operand, basic)

	switch {
	case constant.Compare(value, token.LEQ, lo):
		return []int{less}
	case constant.Compare(value, token.GEQ, hi):
		return []int{greater}
	}

	return nil
}

// integerBounds returns the limits of the operand's integer type.
func (s *comparisonBounds) integerBounds(operand ast.Expr, basic *types.Basic) (lo, hi constant.Value) {
	// Native integer types fit within 64 bits on every Go target.
	width := 64

	switch basic.Kind() {
	case types.Int8, types.Uint8:
		width = 8
	case types.Int16, types.Uint16:
		width = 16
	case types.Int32, types.Uint32:
		width = 32
	default:
	}

	if basic.Info()&types.IsUnsigned != 0 {
		return constant.MakeInt64(0), constant.MakeUint64(math.MaxUint64 >> (64 - width))
	}

	minimum := int64(math.MinInt64) >> (64 - width)

	if s.isLengthOrCapacity(operand) {
		minimum = 0
	}

	return constant.MakeInt64(minimum), constant.MakeInt64(math.MaxInt64 >> (64 - width))
}

// isLengthOrCapacity reports whether operand calls the built-in len or cap.
func (s *comparisonBounds) isLengthOrCapacity(operand ast.Expr) bool {
	call, ok := ast.Unparen(operand).(*ast.CallExpr)
	if !ok {
		return false
	}

	id, ok := ast.Unparen(call.Fun).(*ast.Ident)

	return ok && (s.info.Uses[id] == types.Universe.Lookup("len") || s.info.Uses[id] == types.Universe.Lookup("cap"))
}
