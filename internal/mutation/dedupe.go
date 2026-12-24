package mutation

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"runtime"
	"slices"
	"strconv"
	"sync"

	"github.com/sivchari/gomu/internal/analysis"
)

// mergeDuplicates folds mutants of one file that produce the same mutated
// source into the first of them, so the same program is not built and tested
// twice.
//
// Different mutators reach the same program: Return and StringLiteral both turn
// `return "x"` into `return ""`, and EmptyBlock and StatementRemoval both empty
// a block that holds one statement. The surviving mutant lists every mutator
// that produced it in Mutators. Mutants that cannot be applied are kept as they
// are, for the executor to report. byDeclaration is
// Engine.SetCompareByDeclaration.
func mergeDuplicates(src []byte, filename string, mutants []Mutant, byDeclaration bool) []Mutant {
	keys := mutatedSourceKeys(src, filename, mutants, byDeclaration)

	var (
		merged []Mutant
		first  = make(map[[sha256.Size]byte]int, len(mutants))
	)

	for i, m := range mutants {
		key := keys[i]
		if key == nil {
			merged = append(merged, m)

			continue
		}

		at, seen := first[*key]
		if !seen {
			first[*key] = len(merged)
			merged = append(merged, m)

			continue
		}

		merged[at] = merged[at].withMutator(m.Mutator)

		span := analysis.LineRange{Start: m.SelectionStartLine, End: m.SelectionEndLine}
		if span.Start > 0 && (span.Start != merged[at].SelectionStartLine || span.End != merged[at].SelectionEndLine) &&
			!slices.Contains(merged[at].SelectionAlternatives, span) {
			merged[at].SelectionAlternatives = append(merged[at].SelectionAlternatives, span)
		}

		// The same program is left out whichever mutator it came from.
		if merged[at].skippedBy == "" {
			merged[at].skippedBy = m.skippedBy
		}
	}

	return merged
}

// withMutator returns m with the named mutator added to the mutators that
// produce it. Mutators stays empty while only one mutator is involved.
func (m Mutant) withMutator(name string) Mutant {
	all := m.AllMutators()
	if slices.Contains(all, name) {
		return m
	}

	m.Mutators = append(slices.Clone(all), name)

	return m
}

// mutatedSourceKeys returns, for each mutant, a digest of what src with that
// mutant applied holds, equal for two mutants exactly when that is the same,
// or nil where the mutant cannot be applied.
//
// A mutant changes one top-level declaration, so with byDeclaration only that
// declaration is parsed and printed, as a file of its own: the whole file for
// every mutant takes time that grows with the square of its size.
func mutatedSourceKeys(src []byte, filename string, mutants []Mutant, byDeclaration bool) []*[sha256.Size]byte {
	keys := make([]*[sha256.Size]byte, len(mutants))

	var decls []*declSource
	if byDeclaration {
		decls = declSources(src, filename, mutants)
	}

	var (
		wg  sync.WaitGroup
		sem = make(chan struct{}, runtime.GOMAXPROCS(0))
	)

	for i, m := range mutants {
		sem <- struct{}{}

		wg.Go(func() {
			defer func() { <-sem }()

			if decls == nil {
				if out, err := ApplyMutantToSource(src, filename, m); err == nil {
					sum := sha256.Sum256(out)
					keys[i] = &sum
				}

				return
			}

			keys[i] = decls[i].key(filename, m)
		})
	}

	wg.Wait()

	return keys
}

// What precedes a declaration that is parsed on its own. A file with a grouped
// import declaration is printed, parsed and printed again by format.Node, which
// changes some layouts and rejects a mutant that does not parse, so the
// declaration of such a file gets an empty group to be treated the same.
const (
	declClause        = "package p\n\n"
	declClauseGrouped = "package p\n\nimport (\n)\n\n"
)

// declSource is one top-level declaration of a file.
type declSource struct {
	// start and end are its byte offsets in the file, and at its offset in src.
	start, end, at int
	// src is the declaration as a file of its own, and printed what that
	// prints as, both set for a declaration that holds a mutant.
	src, printed []byte
}

// declSources returns, for each mutant, the declaration of src that holds it,
// or nil if one of them is in none, as a mutant located by its line and column
// alone is taken to be.
func declSources(src []byte, filename string, mutants []Mutant) []*declSource {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}

	all := make([]*declSource, len(file.Decls))

	for i, d := range file.Decls {
		all[i] = &declSource{start: fset.Position(d.Pos()).Offset, end: fset.Position(d.End()).Offset}
	}

	clause := declClause
	if hasGroupedImport(file) {
		clause = declClauseGrouped
	}

	out := make([]*declSource, len(mutants))

	for i, m := range mutants {
		at, _ := slices.BinarySearchFunc(all, m.StartOffset, func(d *declSource, offset int) int {
			return cmp.Compare(d.end, offset+1)
		})
		if m.NodeType == "" || at == len(all) || m.StartOffset < all[at].start || m.EndOffset > all[at].end {
			return nil
		}

		d := all[at]
		if d.src == nil {
			d.at = len(clause)
			d.src = append([]byte(clause), src[d.start:d.end]...)

			if d.printed, err = printSource(filename, d.src); err != nil {
				return nil
			}
		}

		out[i] = d
	}

	return out
}

// hasGroupedImport reports whether file imports with parentheses.
func hasGroupedImport(file *ast.File) bool {
	return slices.ContainsFunc(file.Decls, func(d ast.Decl) bool {
		gen, ok := d.(*ast.GenDecl)

		return ok && gen.Tok == token.IMPORT && gen.Lparen.IsValid()
	})
}

// printSource returns src as ApplyMutantToSource prints it, with no mutant.
func printSource(filename string, src []byte) ([]byte, error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("failed to parse file: %w", err)
	}

	var buf bytes.Buffer

	if err := format.Node(&buf, fset, file); err != nil {
		return nil, fmt.Errorf("failed to write the file: %w", err)
	}

	return buf.Bytes(), nil
}

// key is mutatedSourceKeys for the mutant m of the declaration.
func (d *declSource) key(filename string, m Mutant) *[sha256.Size]byte {
	m.StartOffset += d.at - d.start
	m.EndOffset += d.at - d.start

	out, err := ApplyMutantToSource(d.src, filename, m)
	if err != nil {
		return nil
	}

	// Mutants that change nothing make one program wherever they are; every
	// other one is of the declaration it changed.
	at := d.start
	if bytes.Equal(out, d.printed) {
		at, out = -1, nil
	}

	sum := sha256.Sum256(append(strconv.AppendInt(nil, int64(at), 10), out...))

	return &sum
}
