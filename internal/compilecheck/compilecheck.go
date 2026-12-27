// Package compilecheck decides whether a mutated source file still compiles
// without starting the go command.
//
// The package a file belongs to is loaded once with its dependencies (see
// analysis.BuildContext.Package). A mutant is then checked by re-type-checking
// that one package with go/types, with the mutated file in place of the
// original and the imports served from the export data already read.
package compilecheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/types"
	"strings"
	"sync"

	"github.com/sivchari/gomu/internal/analysis"
)

// maxReportedErrors caps how many type errors a Result message lists.
const maxReportedErrors = 5

// Verdict is the outcome of checking a mutated file.
type Verdict int

const (
	// Unknown means the checker cannot judge the file, for example because its
	// package uses cgo or did not type-check before the mutation. The caller
	// must fall back to compiling it.
	Unknown Verdict = iota
	// Compiles means go/types accepted the mutated package.
	Compiles
	// Fails means go/types rejected the mutated package.
	Fails
)

// Result is the verdict for one mutated file.
type Result struct {
	Verdict Verdict
	// Message lists the type errors when Verdict is Fails, or why the check
	// was not possible when Verdict is Unknown.
	Message string
}

// Checker type-checks mutated files against their already-loaded package. It
// is safe for concurrent use.
type Checker struct {
	bc *analysis.BuildContext

	// spares are the copies of the package sparesOf that no check is using.
	mu       sync.Mutex
	sparesOf *analysis.TypedPackage
	spares   []*scratch
}

// New returns a Checker backed by the packages bc loads. A nil bc is valid:
// every check then reports Unknown.
func New(bc *analysis.BuildContext) *Checker {
	return &Checker{bc: bc}
}

// Check type-checks the package of filePath with src as the content of
// filePath. src must be the whole mutated file.
//
// Where src changes the body of one function only, that function is checked by
// itself first. Src is taken to compile if it passes; every other answer comes
// from checking the whole package.
func (c *Checker) Check(filePath string, src []byte) Result {
	pkg, err := c.bc.LoadPackage(filePath)
	if err != nil {
		return Result{Verdict: Unknown, Message: "package was not type-checked from source: " + err.Error()}
	}

	// A package that is broken before the mutation would make every mutant
	// look unviable.
	if !pkg.Clean {
		return Result{Verdict: Unknown, Message: "package has type errors before mutation"}
	}

	i, ok := pkg.Index(filePath)
	if !ok {
		return Result{Verdict: Unknown, Message: "file is not part of the loaded package"}
	}

	if c.bodyCompiles(pkg, i, src) {
		return Result{Verdict: Compiles}
	}

	// The file set is shared with every other check; the mutated file is
	// removed from it again so a long run does not accumulate one per mutant.
	mutated, err := parser.ParseFile(pkg.Fset, filePath, src, parser.SkipObjectResolution)
	if mutated != nil {
		defer pkg.Fset.RemoveFile(pkg.Fset.File(mutated.FileStart))
	}

	if err != nil {
		return Result{Verdict: Fails, Message: err.Error()}
	}

	files := make([]*ast.File, len(pkg.Files))
	copy(files, pkg.Files)
	files[i] = mutated

	return typeCheck(pkg, files)
}

// typeCheck type-checks files as the package pkg.
func typeCheck(pkg *analysis.TypedPackage, files []*ast.File) Result {
	var (
		errs    []string
		total   int
		missing error
	)

	conf := types.Config{
		Importer: importerFunc(func(path string) (*types.Package, error) {
			imp, err := pkg.Import(path)
			if err != nil {
				missing = err

				return nil, fmt.Errorf("import %q: %w", path, err)
			}

			return imp, nil
		}),
		Sizes:     pkg.Sizes,
		GoVersion: pkg.GoVersion,
		Error: func(err error) {
			total++

			if len(errs) < maxReportedErrors {
				errs = append(errs, err.Error())
			}
		},
	}

	_, err := conf.Check(pkg.Path, pkg.Fset, files, nil)

	// An import that cannot be read is a gap in the checker, not a property
	// of the mutant.
	if missing != nil {
		return Result{Verdict: Unknown, Message: missing.Error()}
	}

	if total == 0 && err == nil {
		return Result{Verdict: Compiles}
	}

	msg := strings.Join(errs, "\n")
	if total > len(errs) {
		msg += fmt.Sprintf("\n(and %d more errors)", total-len(errs))
	}

	if msg == "" && err != nil {
		msg = err.Error()
	}

	return Result{Verdict: Fails, Message: msg}
}

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }
