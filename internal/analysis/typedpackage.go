package analysis

import (
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"golang.org/x/tools/go/packages"
)

// TypedPackage is a package of the active build, type-checked from source.
//
// Its imports are read from the compiled export data of the packages "go list
// -export" produced, so a dependency from any module resolves, and each
// imported package is read once for the whole run.
type TypedPackage struct {
	// Path is the import path of the package.
	Path string
	// Fset holds the positions of Files, which are shared: do not modify them.
	Fset  *token.FileSet
	Files []*ast.File
	// Sources holds what each of Files was parsed from.
	Sources [][]byte
	// Info covers Files, with partial results if the package has type errors.
	Info  *types.Info
	Types *types.Package
	Sizes types.Sizes
	// GoVersion is the language version of the module ("go1.21"), or empty.
	GoVersion string
	// ModulePath and ModuleDir are the import path and the root directory of
	// the module that holds the package; both are empty outside a module.
	ModulePath, ModuleDir string
	// Clean reports that Files type-checked without any error, which is what
	// allows a mutant's errors to be blamed on the mutant.
	Clean bool
	// OutdatedGo is the language version ("go1.26") this build of gomu was
	// made with, set when the package is not Clean and the go command is too
	// new for this build to read what it compiles: building gomu with that go
	// command is what would make the package check.
	OutdatedGo string
	// Compiler is the version of the go command that builds the package, as
	// GoCommandVersion gives it.
	Compiler string

	paths   map[string]int    // file path -> index in Files
	imports map[string]string // import path in source -> package path
	owner   *typedPackages
}

// Index returns the position in Files of the file at path.
func (p *TypedPackage) Index(path string) (int, bool) {
	i, ok := p.paths[filepath.Clean(path)]

	return i, ok
}

// Import returns the package imported by path in the source of p, resolved
// from export data. It is safe for concurrent use.
func (p *TypedPackage) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}

	if resolved, ok := p.imports[path]; ok {
		path = resolved
	}

	return p.owner.importPackage(path)
}

// typedPackages loads TypedPackages on demand, one per package directory.
type typedPackages struct {
	absDir     string
	buildFlags []string
	env        []string

	mu      sync.Mutex
	entries map[string]*typedEntry

	// importMu serializes the export data importer, which is not safe for
	// concurrent use, and guards exports.
	importMu sync.Mutex
	exports  map[string]string // package path -> export data file
	listed   map[string]*packages.Package
	importer types.Importer
	// source takes over from importer once export data proves unreadable.
	source *sourceImporter
}

type typedEntry struct {
	once sync.Once
	pkg  *TypedPackage
	err  error
}

// Package returns the type-checked package that contains the active file
// path. The second result is false when there is none: the file is not part of
// the active build, or its package uses cgo, or could not be loaded. The
// package is loaded, once, on first use.
func (b *BuildContext) Package(path string) (*TypedPackage, bool) {
	pkg, err := b.LoadPackage(path)

	return pkg, err == nil
}

// LoadPackage is Package that says why there is no package: the error names
// the reason.
func (b *BuildContext) LoadPackage(path string) (*TypedPackage, error) {
	if b == nil || !b.IsActive(path) {
		return nil, errors.New("the file is not part of the active build")
	}

	dir := filepath.Dir(path)
	if _, ok := b.packageFiles[dir]; !ok {
		return nil, errors.New("the package was not resolved by the go command")
	}

	pkg, err := b.typed.load(dir)
	if err != nil {
		return nil, err
	}

	if _, ok := pkg.Index(path); !ok {
		return nil, errors.New("the file is not part of the type-checked package")
	}

	return pkg, nil
}

// load returns the typed package in dir, loading it if this is the first call.
func (t *typedPackages) load(dir string) (*TypedPackage, error) {
	t.mu.Lock()

	if t.entries == nil {
		t.entries = make(map[string]*typedEntry)
	}

	e, ok := t.entries[dir]
	if !ok {
		e = &typedEntry{}
		t.entries[dir] = e
	}

	t.mu.Unlock()

	e.once.Do(func() { e.pkg, e.err = t.loadPackage(dir) })

	return e.pkg, e.err
}

// loadPackage loads the package in dir together with its dependencies, and
// type-checks it from source. The error says why the package cannot be
// handled.
func (t *typedPackages) loadPackage(dir string) (*TypedPackage, error) {
	cfg := &packages.Config{
		// NeedDeps makes the export data of every dependency available;
		// without NeedTypes nothing is type-checked by the loader.
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps |
			packages.NeedExportFile | packages.NeedModule | packages.NeedTypesSizes,
		Dir:        dir,
		Env:        t.env,
		BuildFlags: t.buildFlags,
	}

	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		return nil, fmt.Errorf("the go command could not load the package: %w", err)
	}

	if len(pkgs) != 1 {
		return nil, fmt.Errorf("the go command resolved %d packages in %s, want 1", len(pkgs), dir)
	}

	root := pkgs[0]

	t.importMu.Lock()

	if t.exports == nil {
		t.exports = make(map[string]string)
		t.listed = make(map[string]*packages.Package)
	}

	var probe string

	packages.Visit(pkgs, nil, func(p *packages.Package) {
		t.listed[p.PkgPath] = p

		if p.ExportFile != "" {
			t.exports[p.PkgPath] = p.ExportFile

			if p != root {
				probe = p.PkgPath
			}
		}
	})

	t.importMu.Unlock()

	// Whether export data can be read is a matter of the toolchains, so one
	// import tells. It has to be known before the package is checked: packages
	// read from export data and from sources do not mix.
	if probe != "" {
		if _, err := t.importPackage(probe); err != nil {
			return nil, err
		}
	}

	return t.typeCheck(root)
}

// typeCheck parses and type-checks the files of root.
func (t *typedPackages) typeCheck(root *packages.Package) (*TypedPackage, error) {
	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(root.GoFiles))
	sources := make([][]byte, 0, len(root.GoFiles))
	paths := make(map[string]int, len(root.GoFiles))

	for _, name := range root.GoFiles {
		src, err := os.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("the package cannot be read: %w", err)
		}

		f, err := parser.ParseFile(fset, name, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("the package does not parse: %w", err)
		}

		if importsC(f) {
			return nil, errors.New("the package uses cgo")
		}

		paths[filepath.Clean(name)] = len(files)
		files = append(files, f)
		sources = append(sources, src)
	}

	if len(files) == 0 {
		return nil, errors.New("the package has no Go files in the active build")
	}

	imports := make(map[string]string, len(root.Imports))
	for path, imp := range root.Imports {
		imports[path] = imp.PkgPath
	}

	pkg := &TypedPackage{
		Path:    root.PkgPath,
		Fset:    fset,
		Files:   files,
		Sources: sources,
		Sizes:   root.TypesSizes,
		paths:   paths,
		imports: imports,
		owner:   t,
		// The go command picks its toolchain by the module it runs in.
		Compiler: GoCommandVersion(filepath.Dir(root.GoFiles[0]), t.env),
		Info: &types.Info{
			Types: make(map[ast.Expr]types.TypeAndValue),
			Uses:  make(map[*ast.Ident]types.Object),
			Defs:  make(map[*ast.Ident]types.Object),
		},
	}

	if root.Module != nil && root.Module.GoVersion != "" {
		pkg.GoVersion = checkedVersion("go" + root.Module.GoVersion)
	}

	if root.Module != nil {
		pkg.ModulePath, pkg.ModuleDir = root.Module.Path, root.Module.Dir
	}

	errCount := 0
	conf := types.Config{
		Importer:  importerFunc(pkg.Import),
		Sizes:     pkg.Sizes,
		GoVersion: pkg.GoVersion,
		Error:     func(error) { errCount++ },
	}

	// Check reports its errors through conf.Error and still fills in Info.
	pkg.Types, _ = conf.Check(root.PkgPath, fset, files, pkg.Info)
	pkg.Clean = errCount == 0 && len(root.Errors) == 0

	if !pkg.Clean && t.fromSource() {
		pkg.OutdatedGo = ownLanguageVersion()
	}

	return pkg, nil
}

// importsC reports whether f imports "C", which makes it a cgo file whose
// compiled form differs from the file on disk.
func importsC(f *ast.File) bool {
	for _, imp := range f.Imports {
		if path, err := strconv.Unquote(imp.Path.Value); err == nil && path == "C" {
			return true
		}
	}

	return false
}

// importPackage reads the package with the given package path from its export
// data, or from its sources when export data cannot be read.
func (t *typedPackages) importPackage(path string) (*types.Package, error) {
	t.importMu.Lock()
	defer t.importMu.Unlock()

	if t.source == nil {
		if t.importer == nil {
			t.importer = importer.ForCompiler(token.NewFileSet(), "gc", t.lookupExport)
		}

		pkg, err := recoveringImport(t.importer, path)
		if err == nil {
			return pkg, nil
		}

		// Sources stand in for export data that is there but cannot be read.
		if _, ok := t.exports[path]; !ok {
			return nil, fmt.Errorf("import %q: %w", path, err)
		}

		t.source = newSourceImporter(t.listed)
	}

	pkg, err := t.source.Import(path)
	if err != nil {
		return nil, fmt.Errorf("import %q: %w", path, err)
	}

	return pkg, nil
}

// fromSource reports whether dependencies are type-checked from their sources.
func (t *typedPackages) fromSource() bool {
	t.importMu.Lock()
	defer t.importMu.Unlock()

	return t.source != nil
}

// lookupExport opens the export data of a package. importMu must be held.
func (t *typedPackages) lookupExport(path string) (io.ReadCloser, error) {
	file, ok := t.exports[path]
	if !ok {
		return nil, fmt.Errorf("no export data for package %q", path)
	}

	f, err := os.Open(file)
	if err != nil {
		return nil, fmt.Errorf("open export data of %q: %w", path, err)
	}

	return f, nil
}

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }
