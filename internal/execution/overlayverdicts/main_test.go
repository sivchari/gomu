// Package overlayverdicts checks that the verdicts recorded in
// internal/execution/testdata/verdicts are still what the overlay engine says.
// The tests of internal/execution compare the schemata engine with the same
// files.
//
// It is a package of its own so that these tests, which build a program for
// each mutant, run once with "go test ./..." and not again for every mutant of
// internal/execution that gomu tries on itself.
package overlayverdicts

import (
	"os"
	"testing"

	"github.com/sivchari/gomu/internal/testenv"
)

func TestMain(m *testing.M) {
	testenv.ShareBuilds()
	os.Exit(m.Run())
}
