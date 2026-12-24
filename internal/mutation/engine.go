//go:generate go run generate.go

package mutation

import (
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"slices"
	"strings"

	"github.com/sivchari/gomu/internal/analysis"
)

// Engine handles mutation generation.
type Engine struct {
	analyzer   *analysis.Analyzer
	mutators   []Mutator
	root       string
	allMutants bool
	// byDeclaration is how duplicates are found (see SetCompareByDeclaration).
	byDeclaration bool
}

// Mutant represents a single mutation.
//
// Line and Column are for display only. A mutant is located in its file by
// StartOffset, EndOffset and NodeType, which name exactly one AST node even
// where several nodes begin at the same Line:Column (the operands of
// "a && b && c", an ExprStmt and its CallExpr, ...).
type Mutant struct {
	// ID names the mutant across runs. It is derived from the file, the
	// enclosing function, the change and its occurrence in the function, and
	// not from where in the file the mutant is (see assignIDs).
	ID       string `json:"id"`
	FilePath string `json:"filePath"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	// StartOffset and EndOffset are the byte offsets [StartOffset, EndOffset)
	// of the node the mutator was given, and NodeType is its AST type name
	// without package ("BinaryExpr"). Mutants that carry no NodeType (built by
	// hand, or read from a report written before these fields existed) are
	// located by Line:Column alone.
	StartOffset int    `json:"startOffset,omitempty"`
	EndOffset   int    `json:"endOffset,omitempty"`
	NodeType    string `json:"nodeType,omitempty"`
	// Operand selects which child of the target node is mutated when it has
	// several candidates, for example the index into a return statement's
	// results. It is zero for mutators that change the node itself.
	Operand int    `json:"operand,omitempty"`
	Type    string `json:"type"`
	Mutator string `json:"mutator,omitempty"` // Name of the mutator that produced this mutant, as listed by `gomu run --list`
	// Mutators lists every mutator that produced this same change, Mutator
	// first, when mutants of several mutators were merged into this one. It is
	// empty otherwise: use AllMutators.
	Mutators    []string `json:"mutators,omitempty"`
	Original    string   `json:"original"`
	Mutated     string   `json:"mutated"`
	Description string   `json:"description"`
	Context     string   `json:"context,omitempty"`  // Source code context around the mutation
	Function    string   `json:"function,omitempty"` // Enclosing function ("Name" or "Recv.Name"); empty outside any function

	// SelectionStartLine and SelectionEndLine bound the generating AST node
	// in physical source coordinates. Application positions above are unchanged.
	SelectionStartLine int `json:"-"`
	SelectionEndLine   int `json:"-"`
	// SelectionAlternatives retains the nodes of equivalent, deduplicated mutants.
	SelectionAlternatives []analysis.LineRange `json:"-"`

	// skippedBy names the skip rule that leaves the mutant out, if any.
	skippedBy string
	// impossible holds which of "left < right" (-1) and "left > right" (1) no
	// values of the operands of a comparison give.
	impossible []int
}

// SkippedBy returns the name of the rule that left the mutant out of the run,
// or "" for a mutant that is generated.
func (m Mutant) SkippedBy() string { return m.skippedBy }

// ImpossibleOrders returns, for a mutant of a comparison, which of "left is
// less than right" (-1) and "left is greater than right" (1) cannot happen.
func (m Mutant) ImpossibleOrders() []int { return m.impossible }

// DisplayName returns the label shown to users for this mutant: the mutator
// name, falling back to Type for mutants deserialized from older reports.
func (m Mutant) DisplayName() string {
	if m.Mutator != "" {
		return m.Mutator
	}

	return m.Type
}

// AllMutators returns the names of every mutator that produced this mutant,
// Mutator first.
func (m Mutant) AllMutators() []string {
	if len(m.Mutators) > 0 {
		return m.Mutators
	}

	if m.Mutator == "" {
		return nil
	}

	return []string{m.Mutator}
}

// MutatorLabel returns the mutator names shown to users, joined with "+" when
// several mutators produced this mutant.
func (m Mutant) MutatorLabel() string {
	if len(m.Mutators) > 0 {
		return strings.Join(m.Mutators, "+")
	}

	return m.DisplayName()
}

// Result represents the result of testing a mutant.
type Result struct {
	Mutant Mutant `json:"mutant"`
	Status Status `json:"status"`
	// Change says in words what the mutant does, for the reports. It is set
	// for the mutants the tests did not catch.
	Change        string     `json:"change,omitempty"`
	Output        string     `json:"output,omitempty"`
	Error         string     `json:"error,omitempty"`
	ExecutionTime int64      `json:"executionTime,omitempty"` // Execution time in milliseconds
	TestsRun      int        `json:"testsRun,omitempty"`      // Number of tests executed
	TestsFailed   int        `json:"testsFailed,omitempty"`   // Number of tests that failed
	TestOutput    []TestInfo `json:"testOutput,omitempty"`    // Detailed test execution information
	// Engine names how the mutant was executed: "schemata" when it was switched
	// on in a binary built once for its package, "overlay" when it was built
	// on its own.
	Engine string `json:"engine,omitempty"`
	// ExitCode is the exit status of the test binary when it was run directly
	// (the schemata engine): 1 for a failed test, 2 for a panic or a timeout.
	ExitCode int `json:"exitCode,omitempty"`
	// KilledBy is the test that failed with the mutant on, when the engine
	// ran only the tests that reach it (see CoveredBy).
	KilledBy string `json:"killedBy,omitempty"`
	// CoveredBy lists the tests that run the mutated code, shortest first.
	// Only these were run with the mutant on. It is empty when the engine ran
	// all tests whatever they cover, and, with StatusNotCovered, when no test
	// reaches the code.
	CoveredBy []string `json:"coveredBy,omitempty"`
	// Functions are the keys (see analysis.FuncKey) of the functions of the
	// package that the verdict depends on: the one that holds the mutant, and
	// every function the tests that judged it entered. It is nil when that is
	// not known, in which case the verdict depends on the whole package, and
	// empty when it depends on no function but the one that holds the mutant,
	// which has no key. It is not part of a report.
	Functions []string `json:"-"`
	// Reused is set when the verdict was taken over from an earlier run whose
	// package inputs were the same, instead of being decided by this run.
	Reused bool `json:"reused,omitempty"`
}

// TestInfo represents information about a specific test execution.
type TestInfo struct {
	Name     string `json:"name"`               // Test function name
	Package  string `json:"package,omitempty"`  // Package name
	Status   string `json:"status"`             // PASS, FAIL, SKIP
	Duration int64  `json:"duration,omitempty"` // Duration in milliseconds
	Output   string `json:"output,omitempty"`   // Test output/error message
}

// Status represents the outcome of testing a mutant.
type Status string

const (
	// StatusKilled indicates that a mutant was detected by tests.
	StatusKilled Status = "KILLED" // Mutant was detected by tests
	// StatusSurvived indicates that a mutant was not detected by tests.
	StatusSurvived Status = "SURVIVED" // Mutant was not detected by tests
	// StatusTimedOut indicates that tests timed out.
	StatusTimedOut Status = "TIMED_OUT" // Tests timed out
	// StatusError indicates a build or runtime error.
	StatusError Status = "ERROR" // Build or runtime error
	// StatusNotCovered indicates that no test runs the mutated code, so none
	// was run. Like a survivor it was not detected, and it counts as one in
	// the score.
	StatusNotCovered Status = "NOT_COVERED" // No test runs the mutated code
	// StatusNotViable indicates that a mutant causes compilation failure.
	StatusNotViable Status = "NOT_VIABLE" // Mutant causes compilation failure
)

// Mutator interface for different types of mutations.
type Mutator interface {
	Name() string
	Description() string
	CanMutate(node ast.Node) bool
	Mutate(node ast.Node, fset *token.FileSet) []Mutant
	Apply(node ast.Node, mutant Mutant) bool
}

// CursorApplier is an optional interface that mutators can implement
// to support mutations requiring parent node context (e.g., node replacement).
type CursorApplier interface {
	ApplyWithCursor(node ast.Node, replaceFunc func(ast.Node), mutant Mutant) bool
}

// New creates a new mutation engine.
func New() (*Engine, error) {
	analyzer, err := analysis.New()
	if err != nil {
		return nil, fmt.Errorf("failed to create analyzer: %w", err)
	}

	engine := &Engine{
		analyzer: analyzer,
		mutators: make([]Mutator, 0),
	}

	// Register all mutators from generated registry
	engine.mutators = getAllMutators()

	return engine, nil
}

// SetBuildContext makes type analysis follow the active Go build
// configuration. A nil context imposes no restriction.
func (e *Engine) SetBuildContext(bc *analysis.BuildContext) {
	e.analyzer.SetBuildContext(bc)
}

// SetAllMutants makes the engine generate every mutant: the relational and
// logical mutators use every replacement operator instead of the minimal set
// that no test can tell apart from them (a < b becomes <=, >, >=, ==, != and
// not <=, != and false, and && and || are only swapped), and no skip rule
// applies. //gomu:ignore comments still do.
func (e *Engine) SetAllMutants(on bool) {
	e.allMutants = on

	for _, m := range e.mutators {
		switch m := m.(type) {
		case *ConditionalMutator:
			m.AllMutants = on
		case *LogicalMutator:
			m.AllMutants = on
		}
	}
}

// SetCompareByDeclaration makes mutants that give one program be found by
// comparing what each makes of the declaration it changes, not of the whole
// file. The mutants are the same either way.
//
// It is for runs of few mutants, which spend most of their time on whole files.
// Runs of all mutants leave it off: with it, the thousands of test processes of
// spf13/pflag started slower and the run took longer, for no reason found.
func (e *Engine) SetCompareByDeclaration(on bool) {
	e.byDeclaration = on
}

// Generation is the mutants of one file: those to test and those left out.
type Generation struct {
	Mutants []Mutant
	// Skipped are the mutants a skip rule leaves out (see Mutant.SkippedBy).
	Skipped []Mutant
	// Ignored are the mutants a //gomu:ignore comment leaves out.
	Ignored []Mutant
	// Warnings are about //gomu:ignore comments that name no mutator.
	Warnings []string
}

// GenerateMutants returns the mutants of a given file that are to be tested.
func (e *Engine) GenerateMutants(filePath string) ([]Mutant, error) {
	generation, err := e.Generate(filePath)

	return generation.Mutants, err
}

// Generate returns the mutants of a given file, those left out included. The
// IDs do not depend on which are left out.
func (e *Engine) Generate(filePath string) (Generation, error) {
	fileInfo, err := e.analyzer.ParseFile(filePath)
	if err != nil {
		return Generation{}, fmt.Errorf("failed to parse file: %w", err)
	}

	// NewTypeChecker tolerates a nil TypeInfo: some mutation types (e.g. errorNilifyType)
	// still validate via a name-based fallback even without type information.
	typeChecker := NewTypeChecker(fileInfo.TypeInfo)
	typeChecker.SetAllMutants(e.allMutants)

	var allMutants []Mutant

	skips := newSkipper(fileInfo.FileAST, fileInfo.TypeInfo)

	syntactic := syntacticStatements(fileInfo.FileAST)
	valueBodies := valueFuncBodies(fileInfo.FileAST)

	// Walk the AST and apply mutators
	ast.Inspect(fileInfo.FileAST, func(node ast.Node) bool {
		if node == nil {
			return false
		}

		// Removing or emptying these never compiles, but their operands are
		// still mutated.
		if syntactic[node] {
			return true
		}

		// Import paths are string literals but must never be mutated; skip
		// the whole import spec subtree.
		if _, ok := node.(*ast.ImportSpec); ok {
			return false
		}

		for _, mutator := range e.mutators {
			// Emptying such a body always fails with "missing return".
			if valueBodies[node] && mutator.Name() == emptyBlockMutatorName {
				continue
			}

			if mutator.CanMutate(node) {
				mutants := mutator.Mutate(node, fileInfo.FileSet)

				// Filter mutants based on type information
				for i := range mutants {
					mutants[i].FilePath = filePath
					mutants[i].Mutator = mutator.Name()
					mutants[i].SelectionStartLine = fileInfo.FileSet.PositionFor(node.Pos(), false).Line
					mutants[i].SelectionEndLine = fileInfo.FileSet.PositionFor(node.End()-1, false).Line

					locate(fileInfo.FileSet, node, &mutants[i])

					if !typeChecker.IsValidMutation(node, mutants[i]) {
						continue
					}

					if mutants[i].Type == conditionalBinaryType {
						mutants[i].impossible = skips.impossibleOrders(node)
					}

					if !e.allMutants {
						mutants[i].skippedBy = skips.rule(node, mutants[i])
					}

					allMutants = append(allMutants, mutants[i])
				}
			}
		}

		return true
	})

	src, err := os.ReadFile(filePath)
	if err != nil {
		return Generation{}, fmt.Errorf("failed to read file %s: %w", filePath, err)
	}

	allMutants = mergeDuplicates(src, filePath, allMutants, e.byDeclaration)

	// IDs are assigned after merging, so that mutants merged into another do
	// not count as an occurrence of their change, and before any is left out,
	// so that leaving one out does not rename another.
	assignIDs(e.moduleRelative(filePath), functionSpans(fileInfo.FileSet, fileInfo.FileAST), allMutants)

	return e.sortOut(fileInfo, src, allMutants), nil
}

// sortOut separates the mutants to test from those that a skip rule or a
// //gomu:ignore comment leaves out.
func (e *Engine) sortOut(fileInfo *analysis.FileInfo, src []byte, mutants []Mutant) Generation {
	names := make([]string, len(e.mutators))
	for i, m := range e.mutators {
		names[i] = m.Name()
	}

	scopes, warnings := ignoreScopes(fileInfo.FileSet, fileInfo.FileAST, src, names)
	generation := Generation{Warnings: warnings}

	for _, m := range mutants {
		switch {
		case m.skippedBy != "":
			generation.Skipped = append(generation.Skipped, m)
		case slices.ContainsFunc(scopes, func(s ignoreScope) bool { return s.covers(m) }):
			generation.Ignored = append(generation.Ignored, m)
		default:
			generation.Mutants = append(generation.Mutants, m)
		}
	}

	return generation
}

// GetFileSet returns the file set used by the engine.
func (e *Engine) GetFileSet() *token.FileSet {
	return e.analyzer.GetFileSet()
}

// GetMutators returns all mutators in the engine.
func (e *Engine) GetMutators() []Mutator {
	return e.mutators
}

// SupportedMutators returns every registered mutator without requiring a full
// engine (no analyzer is constructed), making it suitable for listing the
// available mutators.
func SupportedMutators() []Mutator {
	return getAllMutators()
}

// syntacticStatements returns the statements that are part of the syntax of
// their parent rather than statements of a block: the communication of a
// select case ("<-ch" in "case <-ch:") and the guard of a type switch
// ("x.(type)" in "switch x.(type)").
func syntacticStatements(file *ast.File) map[ast.Node]bool {
	found := make(map[ast.Node]bool)

	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CommClause:
			if n.Comm != nil {
				found[n.Comm] = true
			}
		case *ast.TypeSwitchStmt:
			found[n.Assign] = true
		}

		return true
	})

	return found
}

// valueFuncBodies returns the bodies of the functions and function literals
// that declare results.
func valueFuncBodies(file *ast.File) map[ast.Node]bool {
	found := make(map[ast.Node]bool)

	ast.Inspect(file, func(n ast.Node) bool {
		var (
			ft   *ast.FuncType
			body *ast.BlockStmt
		)

		switch n := n.(type) {
		case *ast.FuncDecl:
			ft, body = n.Type, n.Body
		case *ast.FuncLit:
			ft, body = n.Type, n.Body
		}

		if body != nil && ft.Results != nil && len(ft.Results.List) > 0 {
			found[body] = true
		}

		return true
	})

	return found
}
