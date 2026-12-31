package schemata

import (
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/schemata/testdata/ownbuild"
)

const testGoMod = ownbuild.GoMod

// loadPackage writes a test module and loads its package and mutants.
func loadPackage(t *testing.T, files map[string]string) (*analysis.TypedPackage, string, []Input) {
	t.Helper()

	pkg, dir, variants := ownbuild.LoadPackage(t, files)
	inputs := make([]Input, len(variants))

	for i, variant := range variants {
		inputs[i] = Input(variant)
	}

	return pkg, dir, inputs
}
