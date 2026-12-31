package schemata

import (
	"flag"
	"testing"

	"github.com/sivchari/gomu/internal/schemata/testdata/ownbuild"
)

// The comparing tests read the output recorded by the TestOwnBuild_ tests.
const ownBuildDir = "testdata/ownbuild"

var update = flag.Bool("update", false, "rewrite the files under testdata/ownbuild from the mutants built by themselves")

var (
	caseValues = ownbuild.Fixture{
		Name: "case_values", Source: caseSrc, TestSource: caseTest, Skip: "var zero, one",
		Types: map[string]bool{typeStringLit: true, typeBoundary: true},
	}
	constExpressions = ownbuild.Fixture{
		Name: "const_expressions", Source: constExprSrc, TestSource: constExprTest, Skip: "var zero, one",
		Types: constExprTypes,
	}
	multiLineSites = ownbuild.Fixture{
		Name: "multi_line_sites", GoMod: "module example.com/m\n\ngo 1.12\n", Source: multiLineSrc, TestSource: multiLineTest,
	}
	minimalConstants = ownbuild.Fixture{
		Name: "minimal_constants", Source: minimalConstSrc, TestSource: minimalConstTest,
		Types: map[string]bool{typeCondBinary: true, typeLogicBinary: true},
	}
	postStatements = ownbuild.Fixture{
		Name: "post_statements", Source: postSrc, TestSource: postTest, Types: statementTypes,
	}
	postStatementsOfAnOldModule = ownbuild.Fixture{
		Name: "post_statements_go112", GoMod: "module example.com/m\n\ngo 1.12\n", Source: postSrc, TestSource: postTest,
		Types: statementTypes,
	}
	statementsAndLiterals = ownbuild.Fixture{
		Name: "statements_and_literals", Source: stmtSrc, TestSource: stmtTest, Types: stmtTypes,
	}
	switchBodies = ownbuild.Fixture{
		Name: "switch_bodies", Source: switchBodySrc, TestSource: switchBodyTest,
		Types: map[string]bool{typeEmptyBlock: true},
	}
)

func checkOwnBuilds(t *testing.T, f ownbuild.Fixture) {
	t.Helper()

	var command string
	if *update {
		command = "go test ./internal/schemata -run '^TestOwnBuild_' -update"
	}

	f.Check(t, ownBuildDir, command)
}

func TestOwnBuild_CaseValues(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, caseValues)
}

func TestOwnBuild_ConstantExpressions(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, constExpressions)
}

func TestOwnBuild_MultiLineSites(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, multiLineSites)
}

func TestOwnBuild_MinimalConstants(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, minimalConstants)
}

func TestOwnBuild_PostStatements(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, postStatements)
}

func TestOwnBuild_PostStatementsOfAnOldModule(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, postStatementsOfAnOldModule)
}

func TestOwnBuild_StatementsAndLiterals(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, statementsAndLiterals)
}

func TestOwnBuild_SwitchBodies(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, switchBodies)
}
