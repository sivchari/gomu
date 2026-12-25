// Package shard splits the mutants of one run over several machines and puts
// the reports of the parts together again.
package shard

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/sivchari/gomu/internal/mutation"
)

// minSlice is the fewest mutants of one package that a part is given when the
// package is split.
//
// Every part that has mutants of a package pays its set-up once: it builds the
// package, runs its tests without a mutant and records which test runs what.
// A slice is worth that once running it takes at least as long. The set-up and
// the run of one mutant both grow with how long the tests take, so their ratio
// says how large a slice has to be: on packages of gomu and cobra a set-up cost
// as much as 10 to 50 mutants (300 where every test has to be recorded alone).
const minSlice = 20

// Parse reads a part written as "i/n", the i-th of n counted from 1.
func Parse(s string) (index, count int, err error) {
	// Without a "/", n is empty and so not a number.
	i, n, _ := strings.Cut(s, "/")
	index, indexErr := strconv.Atoi(i)
	count, countErr := strconv.Atoi(n)

	// Check takes 0/0 for the whole run, which is not something to write.
	if indexErr != nil || countErr != nil || index < 1 || index > count {
		return 0, 0, fmt.Errorf("%q is not a part: write i/n with 1 <= i <= n, such as 2/4", s)
	}

	return index, count, nil
}

// Check says whether index and count name a part. Both zero names the whole
// run.
func Check(index, count int) error {
	if (index == 0 && count == 0) || (index >= 1 && index <= count) {
		return nil
	}

	return fmt.Errorf("invalid part %d/%d: the part must be from 1 to the number of parts", index, count)
}

// Assign returns, for each of mutants, the part from 0 to count-1 that runs it.
// The FilePath of each is relative to the module root, with slashes, and count
// is at least 1.
//
// The answer depends only on the set of mutants and on count: not on their
// order, on stored results or on how long anything takes, so that machines that
// generate the same mutants agree without talking to each other.
//
// A package is spread over as many parts as it has minSlice mutants for, and at
// least one. Its mutants are dealt out one by one in source order, because
// neighbours cost about the same while packages differ widely.
func Assign(mutants []mutation.Mutant, count int) []int {
	order := make([]int, len(mutants))
	for i := range order {
		order[i] = i
	}

	slices.SortFunc(order, func(a, b int) int {
		x, y := mutants[a], mutants[b]

		return cmp.Or(
			strings.Compare(path.Dir(x.FilePath), path.Dir(y.FilePath)),
			strings.Compare(x.FilePath, y.FilePath),
			cmp.Compare(x.StartOffset, y.StartOffset),
			strings.Compare(x.ID, y.ID),
		)
	})

	var packages [][]int

	for _, i := range order {
		last := len(packages) - 1
		if last < 0 || path.Dir(mutants[packages[last][0]].FilePath) != path.Dir(mutants[i].FilePath) {
			packages = append(packages, []int{i})

			continue
		}

		packages[last] = append(packages[last], i)
	}

	// Largest first, so that the small ones even out what the large ones leave.
	// The sort is stable: packages of one size stay in the order of their
	// names.
	slices.SortStableFunc(packages, func(a, b []int) int { return len(b) - len(a) })

	assigned := make([]int, len(mutants))
	load := make([]int, count)

	for _, members := range packages {
		parts := leastLoaded(load, max(1, min(len(load), len(members)/minSlice)))

		for j, i := range members {
			// Shifting by one each round keeps a pattern that repeats along the
			// source, such as three mutants to a comparison, from putting all of
			// one kind into one part.
			part := parts[(j+j/len(parts))%len(parts)]
			assigned[i] = part
			load[part]++
		}
	}

	return assigned
}

// leastLoaded returns the n parts with the fewest mutants so far, the lower
// number first among equals.
func leastLoaded(load []int, n int) []int {
	parts := make([]int, len(load))
	for i := range parts {
		parts[i] = i
	}

	slices.SortStableFunc(parts, func(a, b int) int { return cmp.Compare(load[a], load[b]) })

	return parts[:n]
}

// Hash identifies a set of mutants, whatever their order. The FilePath of each
// is relative to the module root, with slashes.
func Hash(mutants []mutation.Mutant) string {
	lines := make([]string, len(mutants))
	for i, m := range mutants {
		lines[i] = fmt.Sprintf("%s\x00%s\x00%d\x00%d", m.FilePath, m.ID, m.Line, m.Column)
	}

	return HashLines(lines)
}

// HashLines returns the hash of the lines, whatever their order.
func HashLines(lines []string) string {
	sorted := slices.Sorted(slices.Values(lines))

	sum := sha256.New()
	for _, line := range sorted {
		fmt.Fprintf(sum, "%d:%s\n", len(line), line)
	}

	return hex.EncodeToString(sum.Sum(nil))
}
