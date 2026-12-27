package compilecheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"

	"github.com/sivchari/gomu/internal/analysis"
)

// maxUses bounds how often one copy of a package is checked against: go/types
// keeps the scopes of every check in it.
const maxUses = 256

// scratch is a copy of a package that one check at a time adds a function to.
type scratch struct {
	types *types.Package
	uses  int
}

// bodyCompiles reports whether src, as the content of the i-th file of pkg, is
// known to compile from one function: src differs from that file inside the
// body of the function only, and the function type-checks by itself, added as a
// blank function to a copy of the package.
//
// False says nothing; the check of the whole package decides then. So it does
// for a function that names something the original does not, which could close
// an initialization or instantiation cycle through other bodies, and for one
// that names an import less often, which could leave it unused.
func (c *Checker) bodyCompiles(pkg *analysis.TypedPackage, i int, src []byte) bool {
	file, orig := pkg.Files[i], pkg.Sources[i]
	tokFile := pkg.Fset.File(file.FileStart)

	was, text := changedFunc(tokFile, file, orig, src)
	if was == nil {
		return false
	}

	// The function as a file of its own, with the imports of the file it is in.
	alone := []byte("package " + file.Name.Name + "\n")
	imports := 0

	for _, d := range file.Decls {
		if gen, ok := d.(*ast.GenDecl); ok && gen.Tok == token.IMPORT {
			alone = append(append(alone, orig[tokFile.Offset(gen.Pos()):tokFile.Offset(gen.End())]...), '\n')
			imports++
		}
	}

	parsed, err := parser.ParseFile(pkg.Fset, tokFile.Name(), append(alone, text...), parser.SkipObjectResolution)
	if parsed != nil {
		defer pkg.Fset.RemoveFile(pkg.Fset.File(parsed.FileStart))
	}

	if err != nil || len(parsed.Decls) != imports+1 {
		return false
	}

	now, ok := parsed.Decls[imports].(*ast.FuncDecl)
	if !ok || now.Body == nil || !refersAlike(pkg, file, was, now) {
		return false
	}

	into := c.borrow(pkg)
	if into == nil {
		return false
	}

	defer c.giveBack(pkg, into)

	// A blank function declares nothing, so that the copy stays the package.
	now.Name = &ast.Ident{NamePos: now.Name.NamePos, Name: "_"}
	parsed.GoVersion = file.GoVersion

	clean := true
	conf := types.Config{
		Importer:  importerFunc(pkg.Import),
		Sizes:     pkg.Sizes,
		GoVersion: pkg.GoVersion,
		Error:     func(error) { clean = false },
		// One function does not use every import of its file.
		DisableUnusedImportCheck: true,
	}
	err = types.NewChecker(&conf, pkg.Fset, into.types, nil).Files([]*ast.File{parsed})

	return clean && err == nil
}

// changedFunc returns the function of file in whose body alone src differs from
// orig, the content of file, and the text of that function in src, or nil.
func changedFunc(tokFile *token.File, file *ast.File, orig, src []byte) (*ast.FuncDecl, []byte) {
	// The numbers of bytes that orig and src share at their start and end.
	shared, head, tail := min(len(orig), len(src)), 0, 0
	for head < shared && orig[head] == src[head] {
		head++
	}

	for tail < shared-head && orig[len(orig)-1-tail] == src[len(src)-1-tail] {
		tail++
	}

	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if ok && fn.Body != nil && tokFile.Offset(fn.Body.Lbrace) < head && len(orig)-tail <= tokFile.Offset(fn.Body.Rbrace) {
			return fn, src[tokFile.Offset(fn.Pos()) : tokFile.Offset(fn.End())+len(src)-len(orig)]
		}
	}

	return nil, nil
}

// refersAlike reports whether the body of now, which takes the place of was in
// file, has no name that was does not have, predeclared names aside, and every
// name of an import as often.
func refersAlike(pkg *analysis.TypedPackage, file *ast.File, was, now *ast.FuncDecl) bool {
	count := func(fn *ast.FuncDecl) map[string]int {
		names := make(map[string]int)

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				names[id.Name]++
			}

			return true
		})

		return names
	}
	before, after := count(was), count(now)

	for name, n := range after {
		if n > before[name] && (types.Universe.Lookup(name) == nil || pkg.Types.Scope().Lookup(name) != nil) {
			return false
		}
	}

	for _, spec := range file.Imports {
		var name string

		if spec.Name != nil {
			name = spec.Name.Name
		} else {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return false
			}

			imported, err := pkg.Import(path)
			if err != nil {
				return false
			}

			name = imported.Name()
		}

		// Which names come from a dot import cannot be told.
		if name == "." || name != "_" && after[name] < before[name] {
			return false
		}
	}

	return true
}

// borrow returns a copy of pkg that no other check uses, or nil. Copies are
// kept for one package, the one checked last, to bound the memory they take.
func (c *Checker) borrow(pkg *analysis.TypedPackage) *scratch {
	c.mu.Lock()

	if c.sparesOf != pkg {
		c.sparesOf, c.spares = pkg, nil
	}

	if n := len(c.spares); n > 0 {
		spare := c.spares[n-1]
		c.spares = c.spares[:n-1]
		c.mu.Unlock()

		return spare
	}

	c.mu.Unlock()

	conf := types.Config{Importer: importerFunc(pkg.Import), Sizes: pkg.Sizes, GoVersion: pkg.GoVersion}

	copied, err := conf.Check(pkg.Path, pkg.Fset, pkg.Files, nil)
	if err != nil {
		return nil
	}

	return &scratch{types: copied}
}

// giveBack keeps the copy of pkg for the next check.
func (c *Checker) giveBack(pkg *analysis.TypedPackage, used *scratch) {
	used.uses++

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sparesOf == pkg && used.uses < maxUses {
		c.spares = append(c.spares, used)
	}
}
