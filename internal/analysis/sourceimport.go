package analysis

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"go/version"

	"golang.org/x/tools/go/packages"
)

// Export data is written by the go command that runs the tests and read by the
// go/importer gomu was built with, which cannot read the data of a newer Go.
// The dependencies are then type-checked from their sources instead. That needs
// only their declarations, so it takes a fraction of a second where building
// every mutant on its own would take minutes.

// recoveringImport imports path with imp, and reports as an error the panic
// with which the gc importer rejects export data newer than itself.
func recoveringImport(imp types.Importer, path string) (pkg *types.Package, err error) {
	defer func() {
		if r := recover(); r != nil {
			pkg, err = nil, fmt.Errorf("cannot read the export data: %v", r)
		}
	}()

	pkg, err = imp.Import(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the export data: %w", err)
	}

	return pkg, nil
}

// sourceImporter type-checks packages from the files the go command listed,
// each of them once. It is not safe for concurrent use.
type sourceImporter struct {
	fset   *token.FileSet
	listed map[string]*packages.Package // by package path
	done   map[string]*types.Package    // nil while being checked
}

func newSourceImporter(listed map[string]*packages.Package) *sourceImporter {
	return &sourceImporter{
		fset:   token.NewFileSet(),
		listed: listed,
		done:   make(map[string]*types.Package),
	}
}

// Import returns the package at the package path path. Errors in its sources,
// such as syntax the type checker of this build does not know, are ignored:
// a declaration lost to them shows as a type error where it is used.
func (s *sourceImporter) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}

	if pkg, ok := s.done[path]; ok {
		if pkg == nil {
			return nil, errors.New("import cycle through " + path)
		}

		return pkg, nil
	}

	listed, ok := s.listed[path]
	if !ok {
		return nil, fmt.Errorf("no sources for package %q", path)
	}

	s.done[path] = nil

	files := make([]*ast.File, 0, len(listed.GoFiles))

	for _, name := range listed.GoFiles {
		// A file with syntax errors is still returned, with what was parsed.
		f, _ := parser.ParseFile(s.fset, name, nil, parser.SkipObjectResolution)
		if f != nil && f.Name != nil {
			files = append(files, f)
		}
	}

	conf := types.Config{
		Importer: importerFunc(func(imported string) (*types.Package, error) {
			if dep, ok := listed.Imports[imported]; ok {
				imported = dep.PkgPath
			}

			return s.Import(imported)
		}),
		Sizes:            listed.TypesSizes,
		IgnoreFuncBodies: true,
		FakeImportC:      true,
		Error:            func(error) {},
	}

	pkg, _ := conf.Check(path, s.fset, files, nil)
	pkg.MarkComplete()

	s.done[path] = pkg

	return pkg, nil
}

// ownLanguageVersion returns the newest language version ("go1.26") the type
// checker of this build knows.
func ownLanguageVersion() string {
	tags := build.Default.ReleaseTags

	return tags[len(tags)-1]
}

// checkedVersion returns the language version a module of version v is
// type-checked with: the type checker refuses a version newer than its own,
// though the code of such a module rarely needs what it does not know.
func checkedVersion(v string) string {
	if own := ownLanguageVersion(); v != "" && version.Compare(version.Lang(v), own) > 0 {
		return own
	}

	return v
}
