package mutation

import (
	"crypto/sha256"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// rawMutants returns every mutant the mutators make of src, before any is
// merged or left out.
func rawMutants(t *testing.T, name string, src []byte) []Mutant {
	t.Helper()

	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}

	var all []Mutant

	ast.Inspect(file, func(node ast.Node) bool {
		if node == nil {
			return false
		}

		for _, mutator := range getAllMutators() {
			if !mutator.CanMutate(node) {
				continue
			}

			for _, m := range mutator.Mutate(node, fset) {
				m.FilePath, m.Mutator = name, mutator.Name()
				locate(fset, node, &m)
				all = append(all, m)
			}
		}

		return true
	})

	return all
}

// classes numbers the keys by the order they first appear in, so that two
// ways to key the same mutants can be compared. A nil key has class -1.
func classes(keys []*[sha256.Size]byte) []int {
	seen := make(map[[sha256.Size]byte]int)
	out := make([]int, len(keys))

	for i, key := range keys {
		if key == nil {
			out[i] = -1

			continue
		}

		if _, ok := seen[*key]; !ok {
			seen[*key] = len(seen)
		}

		out[i] = seen[*key]
	}

	return out
}

// TestMutatedSourceKeys_SameAsWholeFile checks that mutants have equal keys
// exactly when applying them to the whole file gives the same source.
func TestMutatedSourceKeys_SameAsWholeFile(t *testing.T) {
	t.Parallel()

	sources := map[string]string{
		"duplicates.go": `// Package p has mutants that make the same program.
package p

import "fmt"

var limit, step = 10, 2 // trailing

const a = 1 // one
const bbbbbb = 2 // two

func twice(n int) int {
	n++
	n++
	return n
}

// quoted returns what return and string mutators both empty.
func quoted() string {
	return "x"
}

func block(n int) {
	if n > 0 {
		// only statement
		fmt.Println(n) // shown
	}

	for i := 0; i < n; i++ {
		defer fmt.Println(i)
	}
}

func same(a, b int) bool { return a > b && a > b }
func other(a, b int) bool { return a > b && a > b }

type t struct{ n int }

func (v *t) add(d int) {
	v.n += d
	v.n += d
}
`,
	}

	// format.Node prints a file with a grouped import twice, which changes some
	// layouts and rejects a mutant that does not parse.
	sources["grouped.go"] = `package p

import (
	"sync"
)

type clock struct{ t int }

func (c *clock) advance(d int) { c.t = c.t + d }

func (c *clock) reset() { c.t = 0 }

type number interface {
	int | int8 | float32
}

func wait(stop chan struct{}, wg *sync.WaitGroup) {
	defer wg.Done()

	select {
	case <-stop:
		return
	}
}
`

	paths, err := filepath.Glob(filepath.Join("testdata", "*", "*.go"))
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		sources[path] = string(src)
	}

	for name, source := range sources {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := []byte(source)
			mutants := rawMutants(t, name, src)

			whole := make([]*[sha256.Size]byte, len(mutants))

			for i, m := range mutants {
				if out, err := ApplyMutantToSource(src, name, m); err == nil {
					sum := sha256.Sum256(out)
					whole[i] = &sum
				}
			}

			want, got := classes(whole), classes(mutatedSourceKeys(src, name, mutants, true))

			for i, m := range mutants {
				if got[i] != want[i] {
					t.Errorf("mutant %d (%s at %d:%d, %s) has class %d, want %d",
						i, m.Mutator, m.Line, m.Column, m.Description, got[i], want[i])
				}
			}
		})
	}
}

// TestEngine_SetCompareByDeclaration checks that how duplicates are found
// changes none of the mutants.
func TestEngine_SetCompareByDeclaration(t *testing.T) {
	t.Parallel()

	const src = `package p

func f(a, b int) (string, error) {
	if a > b && a > 0 {
		return "a", nil
	}

	return "", nil
}

func g(a int) int {
	a++

	return a + 0
}
`

	path := filepath.Join(t.TempDir(), "p.go")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	generate := func(byDeclaration bool) []Mutant {
		e, err := New()
		if err != nil {
			t.Fatal(err)
		}

		e.SetCompareByDeclaration(byDeclaration)

		mutants, err := e.GenerateMutants(path)
		if err != nil {
			t.Fatal(err)
		}

		return mutants
	}

	whole, byDeclaration := generate(false), generate(true)
	if len(whole) == 0 || !reflect.DeepEqual(whole, byDeclaration) {
		t.Errorf("by declaration %+v\nwant %+v", byDeclaration, whole)
	}
}
