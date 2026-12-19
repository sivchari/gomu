package mutation

import (
	"fmt"
	"go/ast"
	"go/token"
)

const (
	logicalMutatorName    = "logical"
	logicalBinaryType     = "logical_binary"
	logicalNotRemovalType = "logical_not_removal"
)

// The Mutated values of a logical_binary mutant that replaces the whole
// expression by one of its operands.
const (
	logicalLeftOperand  = "left operand"
	logicalRightOperand = "right operand"
)

// LogicalMutator mutates logical operators.
//
// By default "a && b" is replaced by a, by b, by false and by a == b, and
// "a || b" by a, by b, by true and by a != b: each of these is the result of
// the original in some of the four cases of a and b and not in the others, and
// "a || b" for "a && b" is a union of them. The unions are not generated.
type LogicalMutator struct {
	// AllMutants makes the mutator only swap && and ||, as gomu did before it
	// generated the minimal set.
	AllMutants bool
}

// Name returns the name of the mutator.
func (m *LogicalMutator) Name() string {
	return logicalMutatorName
}

// Description returns a human-readable summary of the mutator.
func (m *LogicalMutator) Description() string {
	return "Replace logical operators (&&, ||) by an operand, a constant or a comparison, and remove negation (!)"
}

// CanMutate returns true if the node can be mutated by this mutator.
func (m *LogicalMutator) CanMutate(node ast.Node) bool {
	if n, ok := node.(*ast.BinaryExpr); ok {
		return m.isLogicalOp(n.Op)
	}

	if n, ok := node.(*ast.UnaryExpr); ok {
		return n.Op == token.NOT
	}

	return false
}

// Mutate generates mutants for the given node.
func (m *LogicalMutator) Mutate(node ast.Node, fset *token.FileSet) []Mutant {
	pos := fset.Position(node.Pos())

	if n, ok := node.(*ast.BinaryExpr); ok {
		return m.mutateBinaryExpr(n, pos)
	}

	if n, ok := node.(*ast.UnaryExpr); ok && n.Op == token.NOT {
		return m.mutateUnaryExpr(n, pos)
	}

	return nil
}

func (m *LogicalMutator) mutateUnaryExpr(expr *ast.UnaryExpr, pos token.Position) []Mutant {
	return []Mutant{
		{
			Line:        pos.Line,
			Column:      pos.Column,
			Type:        logicalNotRemovalType,
			Original:    expr.Op.String(),
			Mutated:     "",
			Description: fmt.Sprintf("Remove %s operator", expr.Op.String()),
		},
	}
}

func (m *LogicalMutator) mutateBinaryExpr(expr *ast.BinaryExpr, pos token.Position) []Mutant {
	replacements := m.getLogicalMutations(expr.Op)

	mutants := make([]Mutant, 0, len(replacements))

	for _, mutated := range replacements {
		mutants = append(mutants, Mutant{
			Line:        pos.Line,
			Column:      pos.Column,
			Type:        logicalBinaryType,
			Original:    expr.Op.String(),
			Mutated:     mutated,
			Description: fmt.Sprintf("Replace %s with %s", expr.Op.String(), mutated),
		})
	}

	return mutants
}

func (m *LogicalMutator) isLogicalOp(op token.Token) bool {
	switch op {
	case token.LAND, token.LOR:
		return true
	default:
		return false
	}
}

// getLogicalMutations returns what op is replaced with: an operator, an
// operand of the expression, or a boolean constant.
func (m *LogicalMutator) getLogicalMutations(op token.Token) []string {
	if m.AllMutants {
		switch op {
		case token.LAND: // &&
			return []string{"||"}
		case token.LOR: // ||
			return []string{"&&"}
		default:
			return nil
		}
	}

	switch op {
	case token.LAND: // &&
		return []string{logicalLeftOperand, logicalRightOperand, boolFalse, "=="}
	case token.LOR: // ||
		return []string{logicalLeftOperand, logicalRightOperand, boolTrue, "!="}
	default:
		return nil
	}
}

// Apply applies the mutation to the given AST node.
func (m *LogicalMutator) Apply(node ast.Node, mutant Mutant) bool {
	if mutant.Type == logicalBinaryType && !replacesExpression(mutant.Mutated) {
		return m.applyBinary(node, mutant)
	}

	if mutant.Type == logicalNotRemovalType {
		// NOT removal requires node replacement via CursorApplier; not supported here.
		return false
	}

	return false
}

// replacesExpression reports whether a logical_binary mutant with this Mutated
// value replaces the whole expression instead of its operator.
func replacesExpression(mutated string) bool {
	return mutated == logicalLeftOperand || mutated == logicalRightOperand || isBoolConst(mutated)
}

// ApplyWithCursor applies the mutations that replace a node: the removal of
// the negation, and the replacement of && and || by an operand or a constant.
func (m *LogicalMutator) ApplyWithCursor(node ast.Node, replaceFunc func(ast.Node), mutant Mutant) bool {
	switch mutant.Type {
	case logicalNotRemovalType:
		expr, ok := node.(*ast.UnaryExpr)
		if !ok || expr.Op != token.NOT {
			return false
		}

		replaceFunc(expr.X)

		return true
	case logicalBinaryType:
		expr, ok := node.(*ast.BinaryExpr)
		if !ok || expr.Op.String() != mutant.Original {
			return false
		}

		switch mutant.Mutated {
		case logicalLeftOperand:
			replaceFunc(expr.X)
		case logicalRightOperand:
			replaceFunc(expr.Y)
		case boolTrue, boolFalse:
			replaceFunc(&ast.Ident{Name: mutant.Mutated})
		default:
			return false
		}

		return true
	default:
		return false
	}
}

// applyBinary applies binary operator mutation.
func (m *LogicalMutator) applyBinary(node ast.Node, mutant Mutant) bool {
	if expr, ok := node.(*ast.BinaryExpr); ok {
		if expr.Op.String() != mutant.Original {
			return false
		}

		newOp := stringToToken(mutant.Mutated)
		if newOp != token.ILLEGAL {
			expr.Op = newOp

			return true
		}
	}

	return false
}
