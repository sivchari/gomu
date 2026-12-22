package mutation

import (
	"go/ast"
	"go/token"
	"go/version"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sivchari/gomu/internal/analysis"
)

// loopVarVersion is the first language version in which each iteration of a
// for loop has variables of its own.
const loopVarVersion = "go1.22"

// compilers caches the version of the go command that builds the code of a
// directory, as analysis.GoCommandVersion gives it.
var compilers sync.Map

// compilerOf returns the version of the go command of dir.
func compilerOf(dir string) string {
	v, ok := compilers.Load(dir)
	if !ok {
		v, _ = compilers.LoadOrStore(dir, analysis.GoCommandVersion(dir, nil))
	}

	s, _ := v.(string)

	return s
}

// goVersions caches the language version of the module of a directory.
var goVersions sync.Map

// moduleGoVersion returns the language version ("go1.21") the go.mod that
// governs dir asks for, or "" if there is none, which is what a module with no
// go directive stands for.
func moduleGoVersion(dir string) string {
	if v, ok := goVersions.Load(dir); ok {
		s, _ := v.(string)

		return s
	}

	var found string

	if data, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "go" {
				found = "go" + fields[1]

				break
			}
		}
	} else if parent := filepath.Dir(dir); parent != dir {
		found = moduleGoVersion(parent)
	}

	goVersions.Store(dir, found)

	return found
}

// loopFollows reports whether the loops of f that must keep one variable for
// all their iterations, because of the version of the module of filename or of
// the file itself, include one that starts at or after the offset end.
//
// None do where the compiler is Go 1.26.3 or later. A compiler up to Go 1.26.2
// reads the language version of a file by the
// position of a loop, which a line directive replaces by one that has no
// version, so that the loops after the directive have the variables of Go 1.22
// whatever the module asks for.
func loopFollows(filename string, f *ast.File, tf *token.File, end int) bool {
	dir := filepath.Dir(filename)
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	if analysis.LineDirectivesKeepLoopVars(compilerOf(dir)) {
		return false
	}

	v := moduleGoVersion(dir)

	if f.GoVersion != "" {
		// The compiler takes the version of the file from its constraint, but
		// not one older than go1.21.
		v = f.GoVersion
		if version.Compare(v, "go1.21") < 0 {
			v = "go1.21"
		}
	}

	if v != "" && version.Compare(v, loopVarVersion) >= 0 {
		return false
	}

	var found bool

	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ForStmt:
			found = found || tf.Offset(n.For) >= end
		case *ast.RangeStmt:
			found = found || tf.Offset(n.For) >= end
		}

		return !found
	})

	return found
}
