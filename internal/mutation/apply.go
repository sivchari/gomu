package mutation

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"

	"golang.org/x/tools/go/ast/astutil"
)

// ApplyMutantToSource returns src with mutant applied, gofmt-formatted.
//
// The target node is the one whose byte span and type equal mutant's
// StartOffset, EndOffset and NodeType, so the inner and outer node of
// "a && b && c" are told apart. A mutant without a NodeType is matched on
// Line:Column instead, first node wins. The registered mutators are tried in
// registry order, CursorApplier first.
func ApplyMutantToSource(src []byte, filename string, mutant Mutant) ([]byte, error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("failed to parse file: %w", err)
	}

	if _, ok := applyToFile(fset, file, mutant); !ok {
		return nil, noTargetError(filename, mutant)
	}

	var buf bytes.Buffer

	if err := format.Node(&buf, fset, file); err != nil {
		return nil, fmt.Errorf("failed to write mutated file: %w", err)
	}

	return buf.Bytes(), nil
}

// noTargetError reports that no node of the file is the one mutant names.
func noTargetError(filename string, mutant Mutant) error {
	return fmt.Errorf("failed to find mutation target at %s:%d:%d (%s, bytes %d-%d)",
		filename, mutant.Line, mutant.Column, mutant.NodeType, mutant.StartOffset, mutant.EndOffset)
}

// applied says where applyToFile made its change.
type applied struct {
	// index is the number of the node the mutant was applied to, counting the
	// nodes in the order astutil.Apply finishes with them.
	index int
	// target is the node, which the mutant may have changed in place.
	target ast.Node
	// replacement is the node that took the place of the target, if the mutant
	// replaces it instead of changing it.
	replacement ast.Node
}

// applyToFile applies mutant to the node of file it names and reports whether
// there was one.
func applyToFile(fset *token.FileSet, file *ast.File, mutant Mutant) (applied, bool) {
	mutators := getAllMutators()

	var res applied

	mutated := false
	visited := 0
	tokFile := fset.File(file.FileStart)

	astutil.Apply(file, nil, func(c *astutil.Cursor) bool {
		if mutated {
			return false
		}

		node := c.Node()
		if node == nil {
			return true
		}

		visited++

		if matchesNode(fset, tokFile, node, mutant) {
			mutated = applyMutantToNode(mutators, node, func(replacement ast.Node) {
				res.replacement = replacement
				c.Replace(replacement)
			}, mutant)
			res.index = visited - 1
			res.target = node
		}

		return !mutated
	})

	return res, mutated
}

// nodeAt returns the node under root that applyToFile would number index in a
// file that is root.
func nodeAt(root ast.Node, index int) ast.Node {
	var (
		found   ast.Node
		visited int
	)

	astutil.Apply(root, nil, func(c *astutil.Cursor) bool {
		node := c.Node()
		if node == nil {
			return true
		}

		if visited == index {
			found = node

			return false
		}

		visited++

		return true
	})

	return found
}

// applyMutantToNode applies mutant to node, trying each mutator's
// CursorApplier.ApplyWithCursor before falling back to its Apply.
func applyMutantToNode(mutators []Mutator, node ast.Node, replace func(ast.Node), mutant Mutant) bool {
	for _, m := range mutators {
		if ca, ok := m.(CursorApplier); ok {
			if ca.ApplyWithCursor(node, replace, mutant) {
				return true
			}
		}
	}

	for _, m := range mutators {
		if m.Apply(node, mutant) {
			return true
		}
	}

	return false
}
