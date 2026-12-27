package gomu

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestHintFor_AsksForNoValueThatCannotBe(t *testing.T) {
	t.Parallel()

	const src = "package p\n\nfunc f(x []int) bool { return len(x) == 0 }\n"

	path := filepath.Join(t.TempDir(), "input.go")
	writeFile(t, path, src)

	engine, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatal(err)
	}

	checked := false

	for _, m := range mutants {
		if m.Mutated != boolFalse {
			continue
		}

		checked = true

		got := hintFor(newSourceReader([]byte(src)), m, "f").missing
		if strings.Contains(got, "len(x) < 0") || !strings.Contains(got, "len(x) == 0") {
			t.Errorf("missing = %q, want the case len(x) == 0 and none below zero", got)
		}
	}

	if !checked {
		t.Fatal("the comparison has no false mutant")
	}
}
