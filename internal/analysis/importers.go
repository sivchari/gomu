package analysis

import (
	"slices"
	"strings"
)

// TestPackage is a package with tests, named by its import path and its
// directory.
type TestPackage struct {
	ImportPath string
	Dir        string
}

// Importers returns the other packages whose test binary links the package in
// dir, directly or not, ordered by import path. Only the packages under the
// directory the hasher lists are looked at, so all of a module's importers are
// found when that is its root. A dir with no package has none.
func (h *InputHasher) Importers(dir string) []TestPackage {
	target, ok := h.importPath(dir)
	if !ok {
		return nil
	}

	var importers []TestPackage

	for path, main := range h.byPath {
		// The main package the go command generates for the tests of a
		// package depends on everything its test binary links.
		tested, ok := strings.CutSuffix(path, ".test")
		if !ok || main.ForTest != "" || main.Standard || tested == target {
			continue
		}

		p := h.byPath[tested]
		if p == nil {
			continue
		}

		linked := slices.ContainsFunc(main.Deps, func(dep string) bool {
			// A variant of a package built for a test is "p [q.test]".
			name, _, _ := strings.Cut(dep, " ")

			return name == target
		})
		if linked {
			importers = append(importers, TestPackage{ImportPath: tested, Dir: p.Dir})
		}
	}

	slices.SortFunc(importers, func(a, b TestPackage) int { return strings.Compare(a.ImportPath, b.ImportPath) })

	return importers
}
