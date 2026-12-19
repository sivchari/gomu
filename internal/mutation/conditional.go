package mutation

import (
	"fmt"
	"go/ast"
	"go/token"
)

const conditionalMutatorName = "conditional"

// ConditionalMutator mutates conditional operators.
//
// By default it generates a minimal set: for each operator, the replacements
// that change the result of the comparison in exactly one of the three cases
// (less, equal, greater), plus the constant that changes it in the remaining
// one. Every other replacement changes the result in a union of those cases,
// so a test that kills these kills them too (Just et al., "Are mutants a valid
// substitute for real faults in software testing?", and "Do redundant mutants
// affect the effectiveness and efficiency of mutation analysis?", ICST 2012).
// The set depends on whether the operands are ordered, which the mutator
// cannot see: it generates the candidates of both and the TypeChecker keeps
// the ones that apply.
//
// The reasoning treats the operands as totally ordered. NaN is not: it
// compares false with everything, so for floats a minimal mutant can be
// stronger or weaker than the argument says. The set is kept for floats
// anyway.
type ConditionalMutator struct {
	// AllMutants makes the mutator generate every replacement operator, as
	// gomu did before it generated the minimal set.
	AllMutants bool
}

// Name returns the name of the mutator.
func (m *ConditionalMutator) Name() string {
	return conditionalMutatorName
}

// Description returns a human-readable summary of the mutator.
func (m *ConditionalMutator) Description() string {
	return "Replace comparison operators (==, !=, <, <=, >, >=) or force the comparison to true or false"
}

// CanMutate returns true if the node can be mutated by this mutator.
func (m *ConditionalMutator) CanMutate(node ast.Node) bool {
	if expr, ok := node.(*ast.BinaryExpr); ok {
		return m.isConditionalOp(expr.Op)
	}

	return false
}

// Mutate generates mutants for the given node.
func (m *ConditionalMutator) Mutate(node ast.Node, fset *token.FileSet) []Mutant {
	var mutants []Mutant

	pos := fset.Position(node.Pos())

	if expr, ok := node.(*ast.BinaryExpr); ok {
		mutants = append(mutants, m.mutateBinaryExpr(expr, pos)...)
	}

	return mutants
}

func (m *ConditionalMutator) mutateBinaryExpr(expr *ast.BinaryExpr, pos token.Position) []Mutant {
	replacements := m.getConditionalMutations(expr.Op)

	// Generate every candidate - validation will be done at compile time or
	// by the TypeChecker. Invalid mutations are classified as NOT_VIABLE
	// during execution or dropped before it.

	mutants := make([]Mutant, 0, len(replacements))

	for _, mutated := range replacements {
		mutants = append(mutants, Mutant{
			Line:        pos.Line,
			Column:      pos.Column,
			Type:        conditionalBinaryType,
			Original:    expr.Op.String(),
			Mutated:     mutated,
			Description: fmt.Sprintf("Replace %s with %s", expr.Op.String(), mutated),
		})
	}

	return mutants
}

func (m *ConditionalMutator) isConditionalOp(op token.Token) bool {
	switch op {
	case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
		return true
	default:
		return false
	}
}

// getConditionalMutations returns what op is replaced with: an operator, or
// "true" or "false" for the whole comparison.
func (m *ConditionalMutator) getConditionalMutations(op token.Token) []string {
	if m.AllMutants {
		return allConditionalMutations(op)
	}

	switch op {
	case token.EQL: // ==
		// <= and >= apply to ordered operands, true to the others.
		return []string{"<=", ">=", boolFalse, boolTrue}
	case token.NEQ: // !=
		// < and > apply to ordered operands, false to the others.
		return []string{"<", ">", boolTrue, boolFalse}
	case token.LSS: // <
		return []string{"<=", "!=", boolFalse}
	case token.LEQ: // <=
		return []string{"<", "==", boolTrue}
	case token.GTR: // >
		return []string{">=", "!=", boolFalse}
	case token.GEQ: // >=
		return []string{">", "==", boolTrue}
	default:
		return nil
	}
}

// allConditionalMutations returns every comparison operator but op.
func allConditionalMutations(op token.Token) []string {
	switch op {
	case token.EQL: // ==
		return []string{"!=", "<", "<=", ">", ">="}
	case token.NEQ: // !=
		return []string{"==", "<", "<=", ">", ">="}
	case token.LSS: // <
		return []string{"<=", ">", ">=", "==", "!="}
	case token.LEQ: // <=
		return []string{"<", ">", ">=", "==", "!="}
	case token.GTR: // >
		return []string{">=", "<", "<=", "==", "!="}
	case token.GEQ: // >=
		return []string{">", "<", "<=", "==", "!="}
	default:
		return nil
	}
}

const conditionalBinaryType = "conditional_binary"

// Apply applies the mutation to the given AST node.
func (m *ConditionalMutator) Apply(node ast.Node, mutant Mutant) bool {
	if mutant.Type == conditionalBinaryType && !isBoolConst(mutant.Mutated) {
		return m.applyBinary(node, mutant)
	}

	return false
}

// ApplyWithCursor replaces the comparison by true or false.
func (m *ConditionalMutator) ApplyWithCursor(node ast.Node, replaceFunc func(ast.Node), mutant Mutant) bool {
	if mutant.Type != conditionalBinaryType || !isBoolConst(mutant.Mutated) {
		return false
	}

	expr, ok := node.(*ast.BinaryExpr)
	if !ok || expr.Op.String() != mutant.Original {
		return false
	}

	replaceFunc(&ast.Ident{Name: mutant.Mutated})

	return true
}

// isBoolConst reports whether s is the spelling of a boolean constant.
func isBoolConst(s string) bool {
	return s == boolTrue || s == boolFalse
}

// applyBinary applies binary operator mutation.
func (m *ConditionalMutator) applyBinary(node ast.Node, mutant Mutant) bool {
	if expr, ok := node.(*ast.BinaryExpr); ok {
		// Verify the original operator matches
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
