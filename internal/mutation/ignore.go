package mutation

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// ignoreDirective is the comment that keeps mutants from being generated:
//
//	//gomu:ignore [reason]
//	//gomu:ignore:mutator[,mutator...] [reason]
//
// At the end of a line it covers the mutants that begin on that line, on a line
// of its own the mutants that begin on the line after the comment block it is
// part of, and in the doc comment of a function all of the function's mutants.
// Without mutator names it covers every mutator. A mutant that several mutators
// produce is covered only when all of them are.
const ignoreDirective = "//gomu:ignore"

// ignoreScope is what one directive covers: the mutants that begin on line, or
// those within [start, end) when line is zero.
type ignoreScope struct {
	line       int
	start, end int
	// mutators are the names the directive is limited to; none means all.
	mutators []string
}

// covers reports whether the directive keeps m from being generated.
func (s ignoreScope) covers(m Mutant) bool {
	if s.line != 0 && m.Line != s.line {
		return false
	}

	if s.line == 0 && (m.NodeType == "" || m.StartOffset < s.start || m.EndOffset > s.end) {
		return false
	}

	if len(s.mutators) == 0 {
		return true
	}

	return !slices.ContainsFunc(m.AllMutators(), func(name string) bool { return !slices.Contains(s.mutators, name) })
}

// ignoreScopes returns what the directives of file cover, and a warning for
// each directive that cannot do what it says. src is the content of the file
// and known the names of the mutators.
func ignoreScopes(fset *token.FileSet, file *ast.File, src []byte, known []string) (scopes []ignoreScope, warnings []string) {
	docs := make(map[*ast.CommentGroup]*ast.FuncDecl)

	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Doc != nil {
			docs[fn.Doc] = fn
		}
	}

	for _, group := range file.Comments {
		for _, comment := range group.List {
			names, ok := parseIgnore(comment.Text)
			if !ok {
				continue
			}

			position := fset.Position(comment.Pos())

			for _, name := range names {
				if !slices.Contains(known, name) {
					warnings = append(warnings, fmt.Sprintf("%s:%d: %s names no mutator %q", position.Filename, position.Line, ignoreDirective, name))
				}
			}

			scope := ignoreScope{mutators: names}

			switch fn := docs[group]; {
			case fn != nil:
				start, end, ok := byteSpan(fset.File(fn.Pos()), fn)
				if !ok {
					continue
				}

				scope.start, scope.end = start, end
			case startsLine(src, fset.File(comment.Pos()).Offset(comment.Pos())):
				scope.line = fset.Position(group.End()).Line + 1
			default:
				scope.line = position.Line
			}

			scopes = append(scopes, scope)
		}
	}

	return scopes, warnings
}

// parseIgnore returns the mutator names of the directive the comment text is,
// and false when it is none. A directive with a colon and no name is reported
// as one that names the empty mutator, so that it covers nothing.
func parseIgnore(text string) ([]string, bool) {
	rest, ok := strings.CutPrefix(text, ignoreDirective)
	if !ok {
		return nil, false
	}

	if rest == "" || rest[0] == ' ' || rest[0] == '\t' {
		return nil, true
	}

	list, ok := strings.CutPrefix(rest, ":")
	if !ok {
		return nil, false
	}

	if i := strings.IndexAny(list, " \t"); i >= 0 {
		list = list[:i]
	}

	return strings.Split(list, ","), true
}

// startsLine reports whether only white space precedes offset on its line.
func startsLine(src []byte, offset int) bool {
	if offset > len(src) {
		return false
	}

	line := src[bytes.LastIndexByte(src[:offset], '\n')+1 : offset]

	return len(bytes.TrimSpace(line)) == 0
}
