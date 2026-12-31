package ownbuild_test

import (
	"flag"
	"os"
	"testing"

	"github.com/sivchari/gomu/internal/schemata/testdata/ownbuild"
	"github.com/sivchari/gomu/internal/testenv"
)

func TestMain(m *testing.M) {
	testenv.ShareBuilds()
	os.Exit(m.Run())
}

var update = flag.Bool("update", false, "rewrite the current header statement golden from mutants built by themselves")

func TestOwnBuild_HeaderStatements(t *testing.T) {
	t.Parallel()

	const goldenDir = "../../testdata/ownbuild"

	var command string
	if *update {
		command = "go test ./internal/schemata/internal/ownbuild -run '^TestOwnBuild_HeaderStatements$' -update"
	}

	t.Run("current", func(t *testing.T) { ownbuild.HeaderStatements.Check(t, goldenDir, command) })
	t.Run("go1.12", func(t *testing.T) { ownbuild.LegacyHeaderStatements.Check(t, goldenDir, "") })
}
