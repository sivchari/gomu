package schemata

import (
	"bytes"
	"go/ast"
	"go/scanner"
	"go/token"
	"strconv"
	"strings"
)

// A site keeps the number of lines of the code it stands for where it can, so
// that the code after it stays on its lines with no line directive, which a
// compiler before go1.26.3 cannot take in front of a loop of a module older
// than Go 1.22. The newlines between operands are written back after the token
// that separates the operands in the new text, and code that is written twice
// is on one line in all but one copy.

// gap writes the newlines between the nodes x and y. It may only be called
// after a token that no semicolon is inserted behind.
func (r *renderer) gap(x, y ast.Node) {
	_, from, _ := offsets(r.fi.tok, x)
	to, _, _ := offsets(r.fi.tok, y)

	r.newlines(from, to)
}

// newlines writes as many newlines as the original has in [a, b).
func (r *renderer) newlines(a, b int) {
	r.lit("%s", strings.Repeat("\n", bytes.Count(r.fi.src[a:b], []byte{'\n'})))
}

// copyOf writes another copy of n, one that runs only while the mutant of the
// site that writes it is on, so that no site inside it needs to be switched. A
// copy of one line is written with kids like any other code.
func (r *renderer) copyOf(n ast.Node, kids []*site) {
	start, end, _ := offsets(r.fi.tok, n)
	r.copyText(start, end, kids)
}

// copyText is copyOf for the original bytes [a, b).
func (r *renderer) copyText(a, b int, kids []*site) {
	if bytes.IndexByte(r.fi.src[a:b], '\n') < 0 {
		r.text(a, b, kids)

		return
	}

	// An init statement that is in front of its statement does not run again in
	// the copy.
	var src []byte

	for _, k := range kids {
		if k.front != nil && k.start >= a && k.end <= b {
			src = append(append(src, r.fi.src[a:k.start]...), noStatement...)
			a = k.end
		}
	}

	tail := r.fi.src[a:b]
	if len(src) > 0 {
		tail = append(src, tail...)
	}

	r.lit("%s", oneLine(tail))
}

// oneLine returns the Go code src without its comments and on one line, with
// the same tokens: the semicolons the newlines stand for are written out.
func oneLine(src []byte) string {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))

	var sc scanner.Scanner

	sc.Init(file, src, nil, 0)

	var (
		out  []string
		auto int // semicolons at the end that no source has
	)

	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}

		switch {
		case tok == token.SEMICOLON:
			if lit == "\n" {
				auto++
			} else {
				auto = 0
			}

			out = append(out, ";")

			continue
		case tok == token.STRING && strings.Contains(lit, "\n"):
			// Only a raw string literal holds a newline; its value has no
			// carriage return.
			lit = strconv.Quote(strings.ReplaceAll(lit[1:len(lit)-1], "\r", ""))
		case lit == "":
			lit = tok.String()
		}

		auto = 0

		out = append(out, lit)
	}

	return strings.Join(out[:len(out)-auto], " ")
}
