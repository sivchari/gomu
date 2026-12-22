package schemata

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"

	"github.com/sivchari/gomu/internal/analysis"
)

// Function entries. A rewritten package can also write down which of its
// functions a run enters, so that a verdict can be tied to the functions the
// tests that decided it ran. The entry into every function of the package, test
// files included, is a pass over a key like that of a site; the keys of the
// functions follow those of the mutants (see Plan.Funcs).
//
// A function literal is part of the function it is written in, and is recorded
// under its key. A function with no key of its own (analysis.FuncKey) is not
// recorded, nor are the function literals in a package variable's initializer.

// Option changes what Build does.
type Option func(*builder)

// WithFunctions makes Build also record the entry into each function of the
// package. testFiles are the test files of the package that the build includes,
// which are rewritten as well; they are not otherwise touched. The functions are
// recorded for all files or for none, as a verdict that left out the functions
// of one file would be kept after they changed: when any file cannot be read,
// the plan has no functions and says why in Untracked.
func WithFunctions(testFiles []string) Option {
	return func(b *builder) {
		b.track = true
		b.testFiles = testFiles
	}
}

// entry is a function body that is recorded: the byte offset just inside its
// opening brace, and the key of the function that holds it.
type entry struct {
	offset int
	name   string
	key    int // set once the functions are numbered
}

// entries returns the bodies of the keyed functions of f, and of the function
// literals in them, in source order.
func entries(f *ast.File, tok *token.File) []entry {
	var out []entry

	add := func(body *ast.BlockStmt, name string) {
		if body == nil {
			return
		}

		if body.Lbrace.IsValid() {
			out = append(out, entry{offset: tok.Offset(body.Lbrace) + 1, name: name})
		}
	}

	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}

		name, ok := analysis.FuncKey(f, fn)
		if !ok {
			continue
		}

		add(fn.Body, name)

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if lit, ok := n.(*ast.FuncLit); ok {
				add(lit.Body, name)
			}

			return true
		})
	}

	slices.SortFunc(out, func(a, b entry) int { return a.offset - b.offset })

	return out
}

// trackFunctions finds the functions to record in the files of the package and
// in its test files. It leaves no trace when it cannot do all of that.
func (b *builder) trackFunctions() {
	if err := b.collectFunctions(); err != nil {
		b.untrack()
		b.plan.Untracked = err.Error()
	}
}

// untrack gives up on recording functions.
func (b *builder) untrack() {
	b.track = false
	b.plan.Funcs = nil
	b.plan.FuncFirst = 0

	for _, fi := range b.files {
		fi.entries = nil
	}

	for path := range b.testOut {
		delete(b.plan.Files, path)
	}

	b.testOut = nil
}

func (b *builder) collectFunctions() error {
	b.plan.FuncFirst = b.plan.IDs + 1

	index := make(map[string]int)

	// key returns the key of the function name.
	key := func(name string) int {
		i, ok := index[name]
		if !ok {
			i = len(b.plan.Funcs)
			index[name] = i
			b.plan.Funcs = append(b.plan.Funcs, name)
		}

		return b.plan.FuncFirst + i
	}

	for _, f := range b.pkg.Files {
		fi, err := b.openFile(b.pkg.Fset.File(f.FileStart).Name())
		if err != nil {
			return err
		}

		fi.entries = entries(fi.ast, fi.tok)

		for i := range fi.entries {
			fi.entries[i].key = key(fi.entries[i].name)
		}
	}

	slices.SortFunc(b.files, func(x, y *fileInfo) int { return x.index - y.index })

	b.testOut = make(map[string]bool)

	for _, path := range b.testFiles {
		out, err := b.rewriteTestFile(path, key)
		if err != nil {
			return err
		}

		if out != nil {
			b.plan.Files[path] = out
			b.testOut[path] = true
		}
	}

	return nil
}

// rewriteTestFile returns the content of the test file at path with the entry
// into each function recorded, or nil if it has no function to record.
func (b *builder) rewriteTestFile(path string, key func(string) int) ([]byte, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the test file: %w", err)
	}

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("cannot parse the test file: %w", err)
	}

	tok := fset.File(f.FileStart)
	if tok == nil {
		return nil, errors.New("the test file has no position")
	}

	fi := &fileInfo{path: path, ast: f, tok: tok, src: src, entries: entries(f, tok)}
	if len(fi.entries) == 0 {
		return nil, nil
	}

	for i := range fi.entries {
		fi.entries[i].key = key(fi.entries[i].name)
	}

	b.render(fi)

	// The rewritten file is not type-checked with the package, so make sure it
	// is at least Go.
	if _, err := parser.ParseFile(token.NewFileSet(), path, fi.out, parser.SkipObjectResolution); err != nil {
		return nil, fmt.Errorf("the rewritten test file does not parse: %w", err)
	}

	return fi.out, nil
}
