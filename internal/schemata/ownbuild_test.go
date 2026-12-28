package schemata

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
)

// A mutant switched on in the one build must make the tests print what they
// print when it is built by itself. What the own builds print is kept in
// testdata/ownbuild, where a change shows in review, and is checked by the
// TestOwnBuild_ tests, which do not rewrite anything. The comparing tests read
// it instead of building a program for each mutant. Regenerate the files with:
//
//	go test ./internal/schemata -run '^TestOwnBuild_' -update
var update = flag.Bool("update", false, "rewrite the files under testdata/ownbuild from the mutants built by themselves")

const ownBuildHeader = "# What the tests print for each mutant built by itself: result, mutant, output.\n" +
	"# Regenerate: go test ./internal/schemata -run '^TestOwnBuild_' -update\n"

// The results a record can have.
const (
	recordPass    = "pass"
	recordFail    = "fail"
	recordNoBuild = "nobuild"
)

// ownBuildFixture is a module whose a.go is mutated and compared both ways.
type ownBuildFixture struct {
	// name is the file in testdata/ownbuild, without its extension.
	name            string
	goMod, src, tst string
	// minimal compares the default set of mutants instead of all of them.
	minimal bool
	// skip leaves out the mutants of the line that contains it.
	skip string
	// types are the kinds compared; nil compares every kind.
	types map[string]bool
	// withoutLineDirectives contains expected output for own builds where an
	// older compiler cannot accept a line directive before a loop.
	withoutLineDirectives string
}

var (
	caseValues = ownBuildFixture{
		name: "case_values", src: caseSrc, tst: caseTest, skip: "var zero, one",
		types: map[string]bool{typeStringLit: true, typeBoundary: true},
	}
	constExpressions = ownBuildFixture{
		name: "const_expressions", src: constExprSrc, tst: constExprTest, skip: "var zero, one",
		types: constExprTypes,
	}
	multiLineSites = ownBuildFixture{
		name: "multi_line_sites", goMod: "module example.com/m\n\ngo 1.12\n", src: multiLineSrc, tst: multiLineTest,
	}
	minimalConstants = ownBuildFixture{
		name: "minimal_constants", src: minimalConstSrc, tst: minimalConstTest, minimal: true,
		types: map[string]bool{typeCondBinary: true, typeLogicBinary: true},
	}
	postStatements = ownBuildFixture{
		name: "post_statements", src: postSrc, tst: postTest, types: statementTypes,
	}
	postStatementsOfAnOldModule = ownBuildFixture{
		name: "post_statements_go112", goMod: "module example.com/m\n\ngo 1.12\n", src: postSrc, tst: postTest,
		types: statementTypes,
	}
	headerStatements = ownBuildFixture{
		name: "header_statements", src: headerSrc, tst: headerTest, types: headerTypes,
	}
	headerStatementsOfAnOldModule = ownBuildFixture{
		name: headerStatements.name, goMod: "module example.com/m\n\ngo 1.12\n", src: headerSrc, tst: headerTest,
		types: headerTypes, withoutLineDirectives: "header_statements_without_line_directives.txt",
	}
	statementsAndLiterals = ownBuildFixture{
		name: "statements_and_literals", src: stmtSrc, tst: stmtTest, types: stmtTypes,
	}
	switchBodies = ownBuildFixture{
		name: "switch_bodies", src: switchBodySrc, tst: switchBodyTest,
		types: map[string]bool{typeEmptyBlock: true},
	}
)

// files returns the module of f.
func (f ownBuildFixture) files() map[string]string {
	files := map[string]string{"a.go": f.src, "a_test.go": f.tst}
	if f.goMod != "" {
		files["go.mod"] = f.goMod
	}

	return files
}

// compared returns the mutants of inputs that f compares.
func (f ownBuildFixture) compared(t *testing.T, inputs []Input) []Input {
	t.Helper()

	skipped := 0
	if f.skip != "" {
		skipped = lineOf(t, f.src, f.skip)
	}

	var out []Input

	for _, in := range inputs {
		if filepath.Base(in.Path) == "a.go" && in.Mutant.Line != skipped && (f.types == nil || f.types[in.Mutant.Type]) {
			out = append(out, in)
		}
	}

	return out
}

func (f ownBuildFixture) path() string {
	return filepath.Join("testdata", "ownbuild", f.name+".txt")
}

// ownBuild is what became of one mutant built by itself.
type ownBuild struct {
	result
	// built is false when the mutant does not compile.
	built bool
}

// line returns the record of b: the result and what was printed, around key.
func (b ownBuild) line(key string) string {
	status := recordNoBuild

	switch {
	case b.built && b.ok:
		status = recordPass
	case b.built:
		status = recordFail
	}

	return fmt.Sprintf("%s\t%s\t%s", status, key, strconv.Quote(b.lines))
}

// ownBuildKeys names each mutant by its position, kind and replacement.
// Mutants that share all of these are numbered in the order they were made.
func ownBuildKeys(inputs []Input) []string {
	keys := make([]string, len(inputs))
	seen := make(map[string]int, len(inputs))

	for i, in := range inputs {
		m := in.Mutant
		key := fmt.Sprintf("%s:%d:%d %s: %s", filepath.Base(in.Path), m.Line, m.Column, m.Type, m.Description)

		seen[key]++
		if n := seen[key]; n > 1 {
			key += fmt.Sprintf(" #%d", n)
		}

		keys[i] = key
	}

	return keys
}

// readOwnBuilds reads expected outcomes keyed by the mutant's position and change.
func readOwnBuilds(t *testing.T, path string) map[string]ownBuild {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s (see -run '^TestOwnBuild_' -update): %v", path, err)
	}

	byKey := map[string]ownBuild{}

	for line := range strings.SplitSeq(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		status, rest, _ := strings.Cut(line, "\t")
		key, quoted, _ := strings.Cut(rest, "\t")

		printed, err := strconv.Unquote(quoted)
		if _, twice := byKey[key]; err != nil || twice || status != recordPass && status != recordFail && status != recordNoBuild {
			t.Fatalf("%s: bad or repeated line %q", path, line)
		}

		byKey[key] = ownBuild{result: result{lines: printed, ok: status == recordPass}, built: status != recordNoBuild}
	}

	return byKey
}

// recorded returns the expected outcome of every compared mutant by Input.Index.
func (f ownBuildFixture) recorded(t *testing.T, inputs []Input, overrides string) map[int]ownBuild {
	t.Helper()

	byKey := readOwnBuilds(t, f.path())
	if overrides != "" {
		for key, b := range readOwnBuilds(t, overrides) {
			if _, ok := byKey[key]; !ok {
				t.Fatalf("%s: override has no record for %s", overrides, key)
			}

			byKey[key] = b
		}
	}

	compared := f.compared(t, inputs)
	out := make(map[int]ownBuild, len(compared))

	for i, key := range ownBuildKeys(compared) {
		b, ok := byKey[key]
		if !ok {
			t.Errorf("%s: no record of the mutant %s", f.path(), key)
		}

		out[compared[i].Index] = b

		delete(byKey, key)
	}

	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		t.Errorf("%s: there is no mutant %s", f.path(), key)
	}

	if t.Failed() {
		t.Fatal("the mutants and the records differ; see -update")
	}

	return out
}

// checkOwnBuilds compares each individually built mutant with the record or
// updates the record if regenerate is set.
func checkOwnBuilds(t *testing.T, f ownBuildFixture, regenerate bool) {
	t.Helper()

	load := loadPackage
	if f.minimal {
		load = loadMinimalPackage
	}

	pkg, dir, inputs := load(t, f.files())
	compared := f.compared(t, inputs)
	got := make([]ownBuild, len(compared))

	var wg sync.WaitGroup

	for i, in := range compared {
		buildSlots <- struct{}{}

		wg.Go(func() {
			defer func() { <-buildSlots }()

			got[i].result, got[i].built = runOverlayWay(t, dir, f.src, in)
		})
	}

	wg.Wait()

	if t.Failed() {
		return
	}

	keys := ownBuildKeys(compared)

	if regenerate {
		lines := make([]string, len(keys))
		for i, key := range keys {
			lines[i] = got[i].line(key)
		}

		if err := os.MkdirAll(filepath.Dir(f.path()), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(f.path(), []byte(ownBuildHeader+strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	var overrides string
	if f.withoutLineDirectives != "" && !analysis.LineDirectivesKeepLoopVars(pkg.Compiler) {
		overrides = filepath.Join("testdata", "ownbuild", f.withoutLineDirectives)
	}

	want := f.recorded(t, inputs, overrides)

	for i, key := range keys {
		if now, then := got[i].line(key), want[compared[i].Index].line(key); now != then {
			t.Errorf("built by itself:\n%s\nrecorded:\n%s", now, then)
		}
	}
}

func TestOwnBuild_CaseValues(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, caseValues, *update)
}

func TestOwnBuild_ConstantExpressions(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, constExpressions, *update)
}

func TestOwnBuild_MultiLineSites(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, multiLineSites, *update)
}

func TestOwnBuild_MinimalConstants(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, minimalConstants, *update)
}

func TestOwnBuild_HeaderStatements(t *testing.T) {
	t.Parallel()

	t.Run("current", func(t *testing.T) { checkOwnBuilds(t, headerStatements, *update) })
	t.Run("go1.12", func(t *testing.T) { checkOwnBuilds(t, headerStatementsOfAnOldModule, false) })
}

func TestOwnBuild_PostStatements(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, postStatements, *update)
}

func TestOwnBuild_PostStatementsOfAnOldModule(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, postStatementsOfAnOldModule, *update)
}

func TestOwnBuild_StatementsAndLiterals(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, statementsAndLiterals, *update)
}

func TestOwnBuild_SwitchBodies(t *testing.T) {
	t.Parallel()
	checkOwnBuilds(t, switchBodies, *update)
}
