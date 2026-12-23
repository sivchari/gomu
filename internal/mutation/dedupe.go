package mutation

import (
	"crypto/sha256"
	"runtime"
	"slices"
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
// are, for the executor to report.
func mergeDuplicates(src []byte, filename string, mutants []Mutant) []Mutant {
	keys := mutatedSourceKeys(src, filename, mutants)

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

// mutatedSourceKeys returns, for each mutant, a digest of src with that mutant
// applied, or nil where the mutant cannot be applied.
func mutatedSourceKeys(src []byte, filename string, mutants []Mutant) []*[sha256.Size]byte {
	keys := make([]*[sha256.Size]byte, len(mutants))

	var (
		wg  sync.WaitGroup
		sem = make(chan struct{}, runtime.GOMAXPROCS(0))
	)

	for i, m := range mutants {
		sem <- struct{}{}

		wg.Go(func() {
			defer func() { <-sem }()

			out, err := ApplyMutantToSource(src, filename, m)
			if err != nil {
				return
			}

			sum := sha256.Sum256(out)
			keys[i] = &sum
		})
	}

	wg.Wait()

	return keys
}
