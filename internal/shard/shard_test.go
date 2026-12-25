package shard

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestParse(t *testing.T) {
	tests := []struct {
		in           string
		index, count int
		wantErr      bool
	}{
		{in: "1/1", index: 1, count: 1},
		{in: "2/4", index: 2, count: 4},
		{in: "4/4", index: 4, count: 4},
		{in: "0/4", wantErr: true},
		{in: "5/4", wantErr: true},
		{in: "0/0", wantErr: true},
		{in: "-1/4", wantErr: true},
		{in: "1/-4", wantErr: true},
		{in: "x", wantErr: true},
		{in: "1", wantErr: true},
		{in: "1/", wantErr: true},
		{in: "/4", wantErr: true},
		{in: "1/4/2", wantErr: true},
		{in: "1/99999999999999999999", wantErr: true},
		{in: "99999999999999999999/99999999999999999999", wantErr: true},
		{in: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			index, count, err := Parse(tt.in)
			if (err != nil) != tt.wantErr || index != tt.index || count != tt.count {
				t.Errorf("Parse(%q) = %d, %d, %v", tt.in, index, count, err)
			}

			if err != nil && !strings.Contains(err.Error(), fmt.Sprintf("%q is not a part", tt.in)) {
				t.Errorf("Parse(%q): the error does not name the value: %v", tt.in, err)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	tests := []struct {
		index, count int
		ok           bool
	}{
		{0, 0, true},
		{1, 1, true},
		{2, 4, true},
		{4, 4, true},
		{0, 4, false},
		{5, 4, false},
		{1, 0, false},
		{0, 1, false},
		{-1, 0, false},
		{0, -1, false},
		{-1, -1, false},
	}

	for _, tt := range tests {
		err := Check(tt.index, tt.count)
		if (err == nil) != tt.ok {
			t.Errorf("Check(%d, %d) = %v", tt.index, tt.count, err)
		}

		if err != nil && !strings.Contains(err.Error(), fmt.Sprintf("invalid part %d/%d", tt.index, tt.count)) {
			t.Errorf("Check(%d, %d): the error does not name the part: %v", tt.index, tt.count, err)
		}
	}
}

// mutantsOf returns sizes[i] mutants of the package "p<i>", spread over two
// files.
func mutantsOf(sizes ...int) []mutation.Mutant {
	var out []mutation.Mutant

	for p, size := range sizes {
		for j := range size {
			out = append(out, mutation.Mutant{
				ID:          fmt.Sprintf("%d-%d", p, j),
				FilePath:    fmt.Sprintf("p%d/f%d.go", p, j%2),
				StartOffset: j / 6, // three mutants of each file share an offset
				Line:        j + 1,
			})
		}
	}

	return out
}

func TestAssign(t *testing.T) {
	tests := []struct {
		name  string
		sizes []int
		count int
		// spread is how many parts each package is expected to be in.
		spread []int
		// loads are the expected sizes of the parts, smallest first.
		loads []int
	}{
		{name: "one_part", sizes: []int{100, 3}, count: 1, spread: []int{1, 1}, loads: []int{103}},
		{name: "large_package", sizes: []int{1000}, count: 4, spread: []int{4}, loads: []int{250, 250, 250, 250}},
		{name: "uneven_rest", sizes: []int{1001}, count: 4, spread: []int{4}, loads: []int{250, 250, 250, 251}},
		{name: "small_stays_whole", sizes: []int{2*minSlice - 1}, count: 4, spread: []int{1}, loads: []int{0, 0, 0, 39}},
		{name: "two_slices", sizes: []int{2 * minSlice}, count: 4, spread: []int{2}, loads: []int{0, 0, 20, 20}},
		// Dealt out in the order of their names, the loads would be 20 and 40.
		{name: "largest_first", sizes: []int{10, 10, 10, 30}, count: 2, spread: []int{1, 1, 1, 1}, loads: []int{30, 30}},
		{name: "small_ones_fill_in", sizes: []int{30, 30, 30, 30}, count: 4, spread: []int{1, 1, 1, 1}, loads: []int{30, 30, 30, 30}},
		{name: "small_beside_large", sizes: []int{400, 5, 5, 5, 5}, count: 4, spread: []int{4, 1, 1, 1, 1}, loads: []int{105, 105, 105, 105}},
		{name: "more_parts_than_mutants", sizes: []int{2}, count: 4, spread: []int{1}, loads: []int{0, 0, 0, 2}},
		{name: "nothing", sizes: nil, count: 3, loads: []int{0, 0, 0}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mutants := mutantsOf(tt.sizes...)
			assigned := Assign(mutants, tt.count)

			if len(assigned) != len(mutants) {
				t.Fatalf("assigned %d of %d mutants", len(assigned), len(mutants))
			}

			loads := make([]int, tt.count)
			perPackage := make(map[string]map[int]int)

			for i, part := range assigned {
				if part < 0 || part >= tt.count {
					t.Fatalf("mutant %s is in part %d of %d", mutants[i].ID, part, tt.count)
				}

				loads[part]++

				dir := mutants[i].FilePath[:2]
				if perPackage[dir] == nil {
					perPackage[dir] = make(map[int]int)
				}

				perPackage[dir][part]++
			}

			slices.Sort(loads)

			if !slices.Equal(loads, tt.loads) {
				t.Errorf("part sizes = %v, want %v", loads, tt.loads)
			}

			for p, want := range tt.spread {
				got := perPackage[fmt.Sprintf("p%d", p)]
				if len(got) != want {
					t.Errorf("package %d is in %d part(s), want %d: %v", p, len(got), want, got)
				}

				for _, n := range got {
					if n < tt.sizes[p]/want || n > tt.sizes[p]/want+1 {
						t.Errorf("package %d is split unevenly: %v", p, got)
					}
				}
			}
		})
	}
}

func TestAssign_DependsOnlyOnTheMutants(t *testing.T) {
	mutants := mutantsOf(301, 45, 7, 7, 120)
	want := make(map[string]int)

	for i, part := range Assign(mutants, 4) {
		want[mutants[i].ID] = part
	}

	for seed := range uint64(5) {
		shuffled := slices.Clone(mutants)
		rand.New(rand.NewPCG(seed, seed)).Shuffle(len(shuffled), func(a, b int) {
			shuffled[a], shuffled[b] = shuffled[b], shuffled[a]
		})

		for i, part := range Assign(shuffled, 4) {
			if id := shuffled[i].ID; want[id] != part {
				t.Fatalf("seed %d: mutant %s moved from part %d to %d", seed, id, want[id], part)
			}
		}

		if Hash(shuffled) != Hash(mutants) {
			t.Fatalf("seed %d: the hash depends on the order", seed)
		}
	}
}

// A repeating pattern along the source, as the three mutants of each
// comparison are, must not put all of one kind into one part.
func TestAssign_MixesKindsThatRepeat(t *testing.T) {
	for _, count := range []int{2, 3, 4} {
		mutants := make([]mutation.Mutant, 144)
		for i := range mutants {
			mutants[i] = mutation.Mutant{ID: fmt.Sprint(i), FilePath: "p/f.go", StartOffset: i}
		}

		kinds := make(map[[2]int]int)
		for i, part := range Assign(mutants, count) {
			kinds[[2]int{part, i % count}]++
		}

		for part := range count {
			for kind := range count {
				if n := kinds[[2]int{part, kind}]; n != 144/count/count {
					t.Errorf("count %d: part %d has %d of kind %d, want %d", count, part, n, kind, 144/count/count)
				}
			}
		}
	}
}
