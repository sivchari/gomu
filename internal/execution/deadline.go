package execution

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
)

// readsDeadline reports whether the tests of the package in dir may ask
// t.Deadline for the end of their run, which only -test.timeout tells them.
//
// It reads the sources, those of the packages of the module that the tests
// import as well, and takes any Deadline method of a file that could be given a
// *testing.T: a wrong yes only costs the early end of a deadlock. Helpers of
// other modules are not read, apart from the script runners known to ask.
func (e *Engine) readsDeadline(dir string) bool {
	if v, ok := e.deadlines.Load(dir); ok {
		if reads, ok := v.(bool); ok {
			return reads
		}
	}

	reads := sourcesReadDeadline(dir)
	e.deadlines.Store(dir, reads)

	return reads
}

// sourcesReadDeadline is readsDeadline without its memory.
func sourcesReadDeadline(dir string) bool {
	root, module := moduleOf(dir)

	queue, seen := []string{filepath.Clean(dir)}, map[string]bool{filepath.Clean(dir): true}

	for k := 0; k < len(queue); k++ {
		files, err := filepath.Glob(filepath.Join(queue[k], "*.go"))
		if err != nil {
			return true
		}

		for _, file := range files {
			test := strings.HasSuffix(file, "_test.go")
			// The tests of an imported package are not built with this one.
			if test && k > 0 {
				continue
			}

			// A file that does not parse fails the build, whatever it asks for.
			f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
			if err != nil {
				continue
			}

			testing := test

			for _, spec := range f.Imports {
				imported, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					continue
				}

				switch base := path.Base(imported); {
				case imported == "testing":
					testing = true
				case test && (base == "testscript" || base == "scripttest"):
					return true
				}

				rel, inModule := strings.CutPrefix(imported, module+"/")
				if imported == module {
					rel, inModule = "", true
				}

				if at := filepath.Join(root, filepath.FromSlash(rel)); module != "" && inModule && !seen[at] {
					seen[at] = true
					queue = append(queue, at)
				}
			}

			if testing && selectsDeadline(f) {
				return true
			}
		}
	}

	return false
}

// selectsDeadline reports whether f names a Deadline field or method.
func selectsDeadline(f *ast.File) bool {
	found := false

	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Deadline" {
			found = true
		}

		return !found
	})

	return found
}

// moduleOf returns the root directory and the path of the module that holds
// dir, both empty where there is none.
func moduleOf(dir string) (root, module string) {
	for at := filepath.Clean(dir); ; at = filepath.Dir(at) {
		if data, err := os.ReadFile(filepath.Join(at, "go.mod")); err == nil {
			return at, modfile.ModulePath(data)
		}

		if at == filepath.Dir(at) {
			return "", ""
		}
	}
}
