package gomu

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

// hint is what `gomu survivors` says about a mutant in words.
type hint struct {
	// change is what the mutant does.
	change string
	// missing is the test that would catch it, when it can be derived, and
	// otherwise what no test checks.
	missing string
}

// maxHintText is the length at which source text in a hint is cut.
const maxHintText = 40

// Mutator types and constants that more than one place refers to.
const (
	typeConditional    = "conditional_binary"
	typeEmptyBlock     = "empty_block"
	typeSwitchCaseBody = "switch_case_body_removal"
	boolTrue           = "true"
	boolFalse          = "false"
)

// Names of the mutated values of the logical mutator that replace the whole
// expression by one of its operands.
const (
	leftOperand  = "left operand"
	rightOperand = "right operand"
)

// shorten collapses the white space of s and cuts it to maxHintText runes with
// an ellipsis.
func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")

	r := []rune(s)
	if len(r) <= maxHintText {
		return s
	}

	return string(r[:maxHintText-3]) + "..."
}

// hintFor describes mutant m, whose code r has read, in plain English. function
// is the function that holds it. A mutant of a kind that is not known, or whose
// code cannot be read, gets a hint that only names what it changes.
func hintFor(r *sourceReader, m mutation.Mutant, function string) hint {
	r.node = r.nodes[nodeID{m.StartOffset, m.EndOffset, m.NodeType}]

	if h, ok := r.describe(m, function); ok {
		return h
	}

	return hint{
		change:  fmt.Sprintf("%s became %s.", code(shorten(m.Original)), code(shorten(m.Mutated))),
		missing: "no test checks this change.",
	}
}

// describeUndetected sets Change of every result that the tests did not catch,
// in the words of Survivors, from the source of its file.
func describeUndetected(results []mutation.Result) {
	readers := make(sourceReaders)

	for i := range results {
		r := &results[i]
		if r.Status != mutation.StatusSurvived && r.Status != mutation.StatusNotCovered {
			continue
		}

		r.Change = readers.hint(r.Mutant).change
	}
}

// sourceReaders reads and parses each file once for all of its mutants: doing
// it for every mutant takes time that grows with the square of its size.
type sourceReaders map[string]*sourceReader

// hint is hintFor from the file of m.
func (readers sourceReaders) hint(m mutation.Mutant) hint {
	r, ok := readers[m.FilePath]
	if !ok {
		// A file that cannot be read leaves a hint that names what the mutant
		// changes.
		src, _ := os.ReadFile(m.FilePath)
		r = newSourceReader(src)
		readers[m.FilePath] = r
	}

	return hintFor(r, m, m.Function)
}

// sourceReader gives the text of the code the mutants of one file were made
// from.
type sourceReader struct {
	src   []byte
	base  int
	nodes map[nodeID]ast.Node
	// node is the node of the mutant being described, nil if src has no such
	// node.
	node ast.Node
}

// nodeID names one node of a file, as a mutant does.
type nodeID struct {
	start, end int
	nodeType   string
}

// newSourceReader parses src. A src that does not parse has no nodes.
func newSourceReader(src []byte) *sourceReader {
	r := &sourceReader{src: src, nodes: make(map[nodeID]ast.Node)}

	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		return r
	}

	f := fset.File(file.Pos())
	r.base = f.Base()

	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return false
		}

		id := nodeID{f.Offset(n.Pos()), f.Offset(n.End()), strings.TrimPrefix(fmt.Sprintf("%T", n), "*ast.")}
		if r.nodes[id] == nil {
			r.nodes[id] = n
		}

		return true
	})

	return r
}

// text returns the source text of n, shortened.
func (r *sourceReader) text(n ast.Node) string {
	return shorten(r.raw(int(n.Pos())-r.base, int(n.End())-r.base))
}

// raw returns src[from:to] as a string, or "" when the range is not in src.
func (r *sourceReader) raw(from, to int) string {
	if from < 0 || to > len(r.src) || from > to {
		return ""
	}

	return string(r.src[from:to])
}

func code(s string) string { return report.CodeSpan(s) }

// describe returns the hint for the kind of m.
func (r *sourceReader) describe(m mutation.Mutant, function string) (hint, bool) {
	returns, returnsError := "no test checks what this function returns.", "no test checks that this function returns the error."
	if function != "" {
		returns = fmt.Sprintf("no test checks what %s returns.", code(function))
		returnsError = fmt.Sprintf("no test checks that %s returns the error.", code(function))
	}

	switch m.Type {
	case typeConditional:
		if e, ok := r.node.(*ast.BinaryExpr); ok {
			return relationalHint(m, r.text(e.X), r.text(e.Y)), true
		}
	case "logical_binary":
		if e, ok := r.node.(*ast.BinaryExpr); ok {
			return logicalHint(m, r.text(e.X), r.text(e.Y)), true
		}
	case "logical_not_removal":
		if e, ok := r.node.(*ast.UnaryExpr); ok {
			return hint{
				change:  fmt.Sprintf("%s became %s.", code(r.text(e)), code(r.text(e.X))),
				missing: fmt.Sprintf("no test checks the result of %s.", code(r.text(e))),
			}, true
		}
	case "branch_condition":
		if e, ok := r.node.(*ast.IfStmt); ok {
			return conditionHint("the condition", "the if body", "must not run", "must run", r.text(e.Cond), m.Mutated), true
		}
	case "loop_condition":
		if e, ok := r.node.(*ast.ForStmt); ok && e.Cond != nil {
			return conditionHint("the loop condition", "the loop", "must stop", "must run", r.text(e.Cond), m.Mutated), true
		}
	case "arithmetic_binary", "bitwise_binary":
		if e, ok := r.node.(*ast.BinaryExpr); ok {
			x, y := r.text(e.X), r.text(e.Y)

			return valueHint(x+" "+m.Original+" "+y, x+" "+m.Mutated+" "+y), true
		}
	case "arithmetic_assign", "remove_self_assignments":
		if e, ok := r.node.(*ast.AssignStmt); ok {
			from, to := int(e.Pos())-r.base, int(e.End())-r.base
			tok := int(e.TokPos) - r.base
			lhs, rhs := shorten(r.raw(from, tok)), shorten(r.raw(tok+len(m.Original), to))

			return effectHint(lhs+" "+m.Original+" "+rhs, lhs+" "+m.Mutated+" "+rhs), true
		}
	case "arithmetic_incdec":
		if e, ok := r.node.(*ast.IncDecStmt); ok {
			x := r.text(e.X)

			return effectHint(x+m.Original, x+m.Mutated), true
		}
	case "invert_negatives":
		if e, ok := r.node.(*ast.UnaryExpr); ok {
			return hint{
				change:  fmt.Sprintf("%s became %s.", code(r.text(e)), code(m.Mutated+r.text(e.X))),
				missing: fmt.Sprintf("no test checks the sign of %s.", code(r.text(e))),
			}, true
		}
	case "expression_removal", "statement_removal", "assignment_removal":
		if r.node != nil {
			return hint{
				change:  fmt.Sprintf("%s is removed.", code(r.text(r.node))),
				missing: "no test checks the effect of this line.",
			}, true
		}
	}

	return fixedHint(m, returns, returnsError)
}

// fixedHint returns the hint of the kinds that are described by a fixed
// sentence and by what the mutant records, without reading the source.
func fixedHint(m mutation.Mutant, returns, returnsError string) (hint, bool) {
	orig, mut := code(shorten(m.Original)), code(shorten(m.Mutated))

	switch m.Type {
	case "boundary_value":
		return hint{
			change:  fmt.Sprintf("the constant %s became %s.", orig, mut),
			missing: fmt.Sprintf("no test depends on the exact value %s here.", orig),
		}, true
	case "return_zero_value":
		return hint{
			change:  fmt.Sprintf("returns the zero value instead of %s.", orig),
			missing: returns,
		}, true
	case "error_nilify":
		return hint{
			change:  fmt.Sprintf("returns `nil` instead of the error %s.", orig),
			missing: returnsError,
		}, true
	case "return_bool_literal":
		return hint{
			change:  fmt.Sprintf("%s became %s.", code("return "+shorten(m.Original)), code("return "+shorten(m.Mutated))),
			missing: returns,
		}, true
	case typeEmptyBlock:
		return hint{change: "the block is emptied.", missing: "no test notices when this block is skipped."}, true
	case typeSwitchCaseBody:
		label := code(shorten(m.Original) + ":")

		return hint{
			change:  fmt.Sprintf("the body of %s is removed.", label),
			missing: fmt.Sprintf("no test reaches %s and checks its effect.", label),
		}, true
	case "string_literal":
		return hint{change: fmt.Sprintf("%s became %s.", orig, mut), missing: "no test checks this string."}, true
	case "break_continue":
		return hint{
			change:  fmt.Sprintf("%s became %s.", orig, mut),
			missing: fmt.Sprintf("no test checks the difference between %s and %s here.", orig, mut),
		}, true
	}

	return hint{}, false
}

// valueHint is the hint of a change to the value of an expression.
func valueHint(orig, mutated string) hint {
	return hint{
		change:  fmt.Sprintf("%s became %s.", code(orig), code(mutated)),
		missing: fmt.Sprintf("no test checks the value of %s.", code(orig)),
	}
}

// effectHint is the hint of a change to a statement.
func effectHint(orig, mutated string) hint {
	return hint{
		change:  fmt.Sprintf("%s became %s.", code(orig), code(mutated)),
		missing: fmt.Sprintf("no test checks the effect of %s.", code(orig)),
	}
}

// conditionHint is the hint of a condition forced to a constant. what names the
// code the condition guards, and stops and runs say what it must do in the
// test that the forced condition gets wrong.
func conditionHint(what, guarded, stops, runs, cond, forced string) hint {
	h := hint{change: fmt.Sprintf("%s %s is forced to %s.", what, code(cond), code(forced))}

	if forced == boolTrue {
		h.missing = fmt.Sprintf("a test where %s is false (%s %s).", code(cond), guarded, stops)
	} else {
		h.missing = fmt.Sprintf("a test where %s is true (%s %s).", code(cond), guarded, runs)
	}

	return h
}

// relationalHint is the hint of a comparison of x and y whose operator was
// replaced by another operator, or the comparison by true or false.
func relationalHint(m mutation.Mutant, x, y string) hint {
	h := hint{change: fmt.Sprintf("%s became %s.", code(x+" "+m.Original+" "+y), code(replacement(m.Mutated, x, y)))}

	type relCase struct {
		order int // -1 less, 0 equal, 1 greater, 2 not equal
		text  string
	}

	cases := []relCase{{0, x + " == " + y}, {2, x + " != " + y}}
	if isOrdering(m.Original) || isOrdering(m.Mutated) {
		cases = []relCase{{-1, x + " < " + y}, {0, x + " == " + y}, {1, x + " > " + y}}
	}

	var differ []string

	for _, c := range cases {
		// len(x) is never below 0, and no uint8 above 255.
		if slices.Contains(m.ImpossibleOrders(), c.order) {
			continue
		}

		was, okWas := compareResult(m.Original, c.order)
		now, okNow := compareResult(m.Mutated, c.order)

		if !okWas || !okNow {
			return hint{change: h.change, missing: "no test checks this change."}
		}

		if was != now {
			differ = append(differ, fmt.Sprintf("%s (expects %t)", c.text, was))
		}
	}

	if len(differ) == 0 && (m.Mutated == boolTrue || m.Mutated == boolFalse) {
		h.missing = "a test that observes a side effect or panic when the original operands are evaluated."

		return h
	}

	h.missing = missingCases(differ)

	return h
}

// replacement is the text of the expression x op y after op was replaced by
// mutated, which may also be a constant.
func replacement(mutated, x, y string) string {
	if mutated == boolTrue || mutated == boolFalse {
		return mutated
	}

	return x + " " + mutated + " " + y
}

func isOrdering(op string) bool {
	switch op {
	case "<", "<=", ">", ">=":
		return true
	}

	return false
}

// compareResult returns what a comparison, an operator or a constant, gives
// when the operands are in the given order: -1 less, 0 equal, 1 greater, and 2
// for "not equal" where the operands are not ordered. ok is false for a
// replacement it does not know.
func compareResult(op string, order int) (result, ok bool) {
	switch op {
	case "==":
		return order == 0, true
	case "!=":
		return order != 0, true
	case "<":
		return order == -1, true
	case "<=":
		return order == -1 || order == 0, true
	case ">":
		return order == 1, true
	case ">=":
		return order == 1 || order == 0, true
	case boolTrue:
		return true, true
	case boolFalse:
		return false, true
	}

	return false, false
}

// logicalHint is the hint of an && or || over a and b that was replaced by an
// operator, an operand or a constant. The missing test is derived from the
// truth table of both.
func logicalHint(m mutation.Mutant, a, b string) hint {
	h := hint{change: fmt.Sprintf("%s became %s.", code(a+" "+m.Original+" "+b), code(logicalReplacement(m.Mutated, a, b)))}

	var differ []string

	for _, c := range []struct{ a, b bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
		was, okWas := logicalResult(m.Original, c.a, c.b)
		now, okNow := logicalResult(m.Mutated, c.a, c.b)

		if !okWas || !okNow {
			return hint{change: h.change, missing: "no test checks this change."}
		}

		if was != now {
			differ = append(differ, fmt.Sprintf("%s (expects %t)", truthCase(a, b, c.a, c.b), was))
		}
	}

	h.missing = missingCases(differ)

	return h
}

// logicalReplacement is the text of a op b after op was replaced by mutated.
func logicalReplacement(mutated, a, b string) string {
	switch mutated {
	case leftOperand:
		return a
	case rightOperand:
		return b
	case boolTrue, boolFalse:
		return mutated
	}

	return a + " " + mutated + " " + b
}

// logicalResult returns what op gives for the truth values x and y of its
// operands.
func logicalResult(op string, x, y bool) (result, ok bool) {
	switch op {
	case "&&":
		return x && y, true
	case "||":
		return x || y, true
	case "==":
		return x == y, true
	case "!=":
		return x != y, true
	case leftOperand:
		return x, true
	case rightOperand:
		return y, true
	case boolTrue:
		return true, true
	case boolFalse:
		return false, true
	}

	return false, false
}

// truthCase says that operands a and b have the truth values x and y.
func truthCase(a, b string, x, y bool) string {
	switch {
	case x && y:
		return fmt.Sprintf("%s and %s are both true", code(a), code(b))
	case !x && !y:
		return fmt.Sprintf("%s and %s are both false", code(a), code(b))
	}

	return fmt.Sprintf("%s is %t and %s is %t", code(a), x, code(b), y)
}

// missingCases joins the cases in which the mutant differs from the original
// into the sentence that asks for a test with one of them.
func missingCases(differ []string) string {
	if len(differ) == 0 {
		return "no operand values distinguish these results."
	}

	return "a test where " + strings.Join(differ, ", or where ") + "."
}
