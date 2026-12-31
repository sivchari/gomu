package ownbuild

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

const ownBuildHeader = "# What the tests print for each mutant built by itself: result, mutant, output.\n"

// The results a record can have.
const (
	recordPass    = "pass"
	recordFail    = "fail"
	recordNoBuild = "nobuild"
)

// Fixture is a module whose a.go is mutated and compared both ways.
type Fixture struct {
	// Name is the file in testdata/ownbuild, without its extension.
	Name                      string
	GoMod, Source, TestSource string
	// Skip leaves out the mutants of the line that contains it.
	Skip string
	// Types are the kinds compared; nil compares every kind.
	Types map[string]bool
	// WithoutLineDirectives contains expected output for own builds where an
	// older compiler cannot accept a line directive before a loop.
	WithoutLineDirectives string
}

// Output is a summary of a fixture test run.
type Output struct {
	Lines  string
	Passed bool
}

// Summarize keeps the lines of the output the test prints on purpose.
func Summarize(out string, ok bool) Output {
	var lines []string

	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "R: ") || strings.HasPrefix(line, "panic:") {
			lines = append(lines, line)
		}
	}

	return Output{Lines: strings.Join(lines, "\n"), Passed: ok}
}

// runOverlayWay builds the module in dir with in applied by itself, the way the
// overlay engine does, and runs its tests. built is false when the mutant does
// not compile.
func runOverlayWay(t *testing.T, dir, src string, in Input) (res Output, built bool) {
	t.Helper()

	mutated, err := mutation.ApplyMutantToSourceKeepingLines([]byte(src), in.Path, in.Mutant)
	if err != nil {
		t.Errorf("apply %s: %v", in.Mutant.Description, err)

		return Output{}, false
	}

	work := t.TempDir()

	for _, name := range []string{"go.mod", "a_test.go"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Error(err)

			return Output{}, false
		}

		if err := os.WriteFile(filepath.Join(work, name), data, 0o600); err != nil {
			t.Error(err)

			return Output{}, false
		}
	}

	if err := os.WriteFile(filepath.Join(work, filepath.Base(in.Path)), mutated, 0o600); err != nil {
		t.Error(err)

		return Output{}, false
	}

	// An emptied select blocks for good: the timeout ends the run, with the same
	// message however it is built.
	cmd := exec.Command("go", "test", "-count=1", "-vet=off", "-v", "-timeout="+TimeLimit, ".")
	cmd.Dir = work

	out, err := cmd.CombinedOutput()
	if bytes.Contains(out, []byte("[build failed]")) || bytes.Contains(out, []byte("[setup failed]")) {
		return Output{}, false
	}

	return Summarize(string(out), err == nil), true
}

// Files returns the contents of the fixture module.
func (f Fixture) Files() map[string]string {
	files := map[string]string{"a.go": f.Source, "a_test.go": f.TestSource}
	if f.GoMod != "" {
		files["go.mod"] = f.GoMod
	}

	return files
}

// Compared returns the mutants included in the fixture's records.
func (f Fixture) Compared(t *testing.T, inputs []Input) []Input {
	t.Helper()

	skipped := 0
	if f.Skip != "" {
		skipped = LineOf(t, f.Source, f.Skip)
	}

	var out []Input

	for _, in := range inputs {
		if filepath.Base(in.Path) == "a.go" && in.Mutant.Line != skipped && (f.Types == nil || f.Types[in.Mutant.Type]) {
			out = append(out, in)
		}
	}

	return out
}

func (f Fixture) path(dir string) string {
	return filepath.Join(dir, f.Name+".txt")
}

// Record holds the outcome of building and testing one mutant on its own.
type Record struct {
	Output
	// Built is false when the mutant does not compile.
	Built bool
}

// line returns the record of b: the result and what was printed, around key.
func (b Record) line(key string) string {
	status := recordNoBuild

	switch {
	case b.Built && b.Passed:
		status = recordPass
	case b.Built:
		status = recordFail
	}

	return fmt.Sprintf("%s\t%s\t%s", status, key, strconv.Quote(b.Lines))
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
func readOwnBuilds(t *testing.T, path string) map[string]Record {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s (see -run '^TestOwnBuild_' -update): %v", path, err)
	}

	byKey := map[string]Record{}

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

		byKey[key] = Record{Output: Output{Lines: printed, Passed: status == recordPass}, Built: status != recordNoBuild}
	}

	return byKey
}

// Recorded returns the expected outcome of each compared mutant by index.
func (f Fixture) Recorded(t *testing.T, goldenDir string, compared []Input, overrides string) map[int]Record {
	t.Helper()

	byKey := readOwnBuilds(t, f.path(goldenDir))
	if overrides != "" {
		for key, b := range readOwnBuilds(t, overrides) {
			if _, ok := byKey[key]; !ok {
				t.Fatalf("%s: override has no record for %s", overrides, key)
			}

			byKey[key] = b
		}
	}

	out := make(map[int]Record, len(compared))

	for i, key := range ownBuildKeys(compared) {
		b, ok := byKey[key]
		if !ok {
			t.Errorf("%s: no record of the mutant %s", f.path(goldenDir), key)
		}

		out[compared[i].Index] = b

		delete(byKey, key)
	}

	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		t.Errorf("%s: there is no mutant %s", f.path(goldenDir), key)
	}

	if t.Failed() {
		t.Fatal("the mutants and the records differ; see -update")
	}

	return out
}

// Check compares each mutant built on its own with the golden record.
// If updateCommand is given, it regenerates that record and includes the command in its header.
func (f Fixture) Check(t *testing.T, goldenDir, updateCommand string) {
	t.Helper()

	pkg, dir, inputs := LoadPackage(t, f.Files())
	compared := f.Compared(t, inputs)
	got := make([]Record, len(compared))

	var wg sync.WaitGroup

	for i, in := range compared {
		BuildSlots <- struct{}{}

		wg.Go(func() {
			defer func() { <-BuildSlots }()

			got[i].Output, got[i].Built = runOverlayWay(t, dir, f.Source, in)
		})
	}

	wg.Wait()

	if t.Failed() {
		return
	}

	keys := ownBuildKeys(compared)

	if updateCommand != "" {
		lines := make([]string, len(keys))
		for i, key := range keys {
			lines[i] = got[i].line(key)
		}

		if err := os.MkdirAll(filepath.Dir(f.path(goldenDir)), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(f.path(goldenDir), []byte(ownBuildHeader+"# Regenerate: "+updateCommand+"\n"+strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	var overrides string
	if f.WithoutLineDirectives != "" && !analysis.LineDirectivesKeepLoopVars(pkg.Compiler) {
		overrides = filepath.Join(goldenDir, f.WithoutLineDirectives)
	}

	want := f.Recorded(t, goldenDir, compared, overrides)

	for i, key := range keys {
		if now, then := got[i].line(key), want[compared[i].Index].line(key); now != then {
			t.Errorf("built by itself:\n%s\nrecorded:\n%s", now, then)
		}
	}
}
