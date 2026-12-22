package schemata

import (
	"bytes"
	"errors"
	"go/ast"
	"go/version"
	"slices"
	"sort"

	"github.com/sivchari/gomu/internal/analysis"
)

// genericsVersion is the first language version with the type parameters the
// run-time helpers are written with.
const genericsVersion = "go1.18"

// needsGenerics reports whether code in a module of language version v has to
// ask for generics itself. A module with no go directive is go1.16 to the go
// command, which v == "" stands for.
func needsGenerics(v string) bool {
	return v == "" || version.Compare(v, genericsVersion) < 0
}

// loopVarVersion is the first language version in which each iteration of a
// for loop has variables of its own.
const loopVarVersion = "go1.22"

// keepsLoopVars reports whether the loops of fi, as the compiler sees the
// file, still have one variable for all their iterations, and fi has loops.
//
// A compiler up to Go 1.26.2 finds the language version of a file by the
// position of a loop, which a line directive replaces by one the version is not
// known for, so that the loops after the directive have the variables of
// Go 1.22 whatever the module asks for. The rewrite has to write no directive
// where a loop would follow it.
func (b *builder) keepsLoopVars(fi *fileInfo) bool {
	if analysis.LineDirectivesKeepLoopVars(b.pkg.Compiler) || len(fi.loopOffsets()) == 0 {
		return false
	}

	v := b.pkg.GoVersion

	if fv := fi.ast.GoVersion; fv != "" {
		// The compiler takes the version of the file from its constraint, but
		// not one older than go1.21.
		v = fv
		if version.Compare(v, "go1.21") < 0 {
			v = "go1.21"
		}
	}

	return v == "" || version.Compare(v, loopVarVersion) < 0
}

// loopOffsets returns the offsets of the for and range statements of fi in
// order.
func (fi *fileInfo) loopOffsets() []int {
	if fi.loops != nil || fi.ast == nil {
		return fi.loops
	}

	fi.loops = []int{}

	ast.Inspect(fi.ast, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ForStmt:
			fi.loops = append(fi.loops, fi.tok.Offset(n.For))
		case *ast.RangeStmt:
			fi.loops = append(fi.loops, fi.tok.Offset(n.For))
		}

		return true
	})

	slices.Sort(fi.loops)

	return fi.loops
}

// hasLoop reports whether a for or range statement starts in src[a:b].
func (fi *fileInfo) hasLoop(a, b int) bool {
	loops := fi.loopOffsets()
	i := sort.SearchInts(loops, a)

	return i < len(loops) && loops[i] < b
}

// langVersion returns the language version the rewritten package is
// type-checked with.
func (b *builder) langVersion() string {
	if b.upgrade {
		return genericsVersion
	}

	return b.pkg.GoVersion
}

// goBuildPrefix is how a //go:build line starts.
var goBuildPrefix = []byte("//go:build ")

// findConstraint locates the expression of the //go:build line of the file
// header src[:pkgOff]. The zero span means the file has no such line. A file
// that has only the older "// +build" form is refused, because a //go:build
// line would replace its constraint rather than add to it.
func findConstraint(src []byte, pkgOff int) (span, error) {
	var (
		found    span
		oldStyle bool
	)

	for pos := 0; pos < pkgOff; {
		end := bytes.IndexByte(src[pos:pkgOff], '\n')
		if end < 0 {
			end = pkgOff - pos
		}

		line := src[pos : pos+end]

		switch trimmed := bytes.TrimRight(line, " \t\r"); {
		case bytes.HasPrefix(trimmed, goBuildPrefix) && found == (span{}):
			start := pos + len(goBuildPrefix)
			found = span{start, pos + len(trimmed)}
		case bytes.HasPrefix(trimmed, []byte("// +build")), bytes.HasPrefix(trimmed, []byte("//+build")):
			oldStyle = true
		}

		pos += end + 1
	}

	if found == (span{}) && oldStyle {
		return span{}, errors.New("the file is constrained by a // +build line only, which a go:build line would replace")
	}

	return found, nil
}

// lineDirectiveReason is why a site is left to the overlay engine where its
// line directive would be followed by a loop.
const lineDirectiveReason = "a line directive would give the loops after it a variable for each iteration, " +
	"which the module's language version does not"

// newlinesAfter returns the offsets of the first two newlines of the white space
// that starts at at, if it can lose them without changing the code: a line
// comment that follows must keep a line start of its own, as the compiler reads
// the directives in it, such as //go:embed, only there.
func newlinesAfter(src []byte, at int) ([2]int, bool) {
	var lines []int

	i := at

	for ; i < len(src) && bytes.IndexByte([]byte(" \t\r\n"), src[i]) >= 0; i++ {
		if src[i] == '\n' {
			lines = append(lines, i)
		}
	}

	keep := 0
	if bytes.HasPrefix(src[i:], []byte("//")) {
		keep = 1
	}

	if len(lines) < 2+keep {
		return [2]int{}, false
	}

	return [2]int{lines[0], lines[1]}, true
}

// freeHeaderLine returns the span of a line of the file header src[:pkgOff]
// that is blank or an ordinary comment, outside any block comment. The line can
// be given to a //go:build line without moving any other line.
func freeHeaderLine(src []byte, pkgOff int) (span, bool) {
	inBlock := false

	for pos := 0; pos < pkgOff; {
		end := bytes.IndexByte(src[pos:pkgOff], '\n')
		if end < 0 {
			return span{}, false
		}

		line := bytes.TrimSpace(src[pos : pos+end])

		if !inBlock && (len(line) == 0 || bytes.Equal(line, []byte("//")) || isPlainComment(line)) {
			return span{pos, pos + end}, true
		}

		inBlock = endsInBlockComment(line, inBlock)
		pos += end + 1
	}

	return span{}, false
}

// isPlainComment reports whether line is a line comment that is no directive
// of the compiler or the go command.
func isPlainComment(line []byte) bool {
	text, ok := bytes.CutPrefix(line, []byte("// "))

	return ok && !bytes.HasPrefix(text, []byte("+build"))
}

// endsInBlockComment reports whether a block comment is open after line, given
// whether one was open before it.
func endsInBlockComment(line []byte, open bool) bool {
	for {
		if open {
			_, rest, found := bytes.Cut(line, []byte("*/"))
			if !found {
				return true
			}

			line, open = rest, false

			continue
		}

		block := bytes.Index(line, []byte("/*"))
		if comment := bytes.Index(line, []byte("//")); block < 0 || (comment >= 0 && comment < block) {
			return false
		}

		line, open = line[block+2:], true
	}
}

// header writes src[:end] with a request for go1.18 added to the file's
// build constraints.
//
// A file that has no constraint gets one on a line of its own and a blank line
// after it. They move the lines of the original, which is undone where the
// original has two newlines to spare after the package clause. Otherwise the
// constraint takes the place of a blank line or a comment of the header, which
// moves nothing, and where there is none of those either, a line directive puts
// the first line of the original back on line 1.
func (r *renderer) header(end int) {
	fi := r.fi

	switch {
	case !r.b.upgrade || r.plain:
		r.buf.Write(fi.src[:end])
	case fi.constraint != (span{}):
		r.buf.Write(fi.src[:fi.constraint.start])
		r.lit("(%s) && %s", fi.src[fi.constraint.start:fi.constraint.end], genericsVersion)
		r.buf.Write(fi.src[fi.constraint.end:end])
	case r.inPlace != (span{}):
		r.buf.Write(fi.src[:r.inPlace.start])
		r.lit("//go:build %s", genericsVersion)
		r.buf.Write(fi.src[r.inPlace.end:end])
	default:
		r.lit("//go:build %s\n\n", genericsVersion)

		if !r.dropped {
			r.lit("//line :1\n")
		}

		r.buf.Write(fi.src[:end])
	}
}
