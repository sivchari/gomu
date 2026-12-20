package schemata

import (
	"bytes"
	"errors"
	"go/version"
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

// header writes src[:end] with a request for go1.18 added to the file's
// build constraints, without moving any line of the original.
func (r *renderer) header(end int) {
	fi := r.fi

	switch {
	case !r.b.upgrade || r.plain:
		r.buf.Write(fi.src[:end])
	case fi.constraint != (span{}):
		r.buf.Write(fi.src[:fi.constraint.start])
		r.lit("(%s) && %s", fi.src[fi.constraint.start:fi.constraint.end], genericsVersion)
		r.buf.Write(fi.src[fi.constraint.end:end])
	default:
		// The constraint needs a blank line after it, and the line directive
		// puts the original's first line back on line 1.
		r.lit("//go:build %s\n\n//line :1\n", genericsVersion)
		r.buf.Write(fi.src[:end])
	}
}
