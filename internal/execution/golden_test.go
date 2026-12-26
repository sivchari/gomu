package execution

import (
	"context"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// Both engines must judge every mutant of a comparedRun alike. The overlay
// engine is the reference: its verdicts are kept in testdata/verdicts, where a
// change of them shows in review, and are checked by the TestOverlay_ tests.
// The tests of the schemata engine compare with the file, so that they do not
// build a program for each mutant. Regenerate the files with:
//
//	go test ./internal/execution -run '^TestOverlay_' -update
var update = flag.Bool("update", false, "rewrite the verdicts under testdata/verdicts from the overlay engine")

const verdictsHeader = "# Verdicts of the overlay engine, the reference of the schemata engine.\n" +
	"# Regenerate: go test ./internal/execution -run '^TestOverlay_' -update\n"

// comparedRun is a set of mutants that both engines run.
type comparedRun struct {
	// name is the file in testdata/verdicts, without its extension.
	name     string
	dir      string
	bc       *analysis.BuildContext
	mutants  []mutation.Mutant
	testArgs []string
	workers  int
	timeout  int
	// errorIsVerdict allows an error to be recorded, which otherwise says
	// that the machine could not run the mutant.
	errorIsVerdict bool
}

// engine returns an engine of the given mode for c, closed when the test ends.
func (c comparedRun) engine(t *testing.T, mode Mode) *Engine {
	t.Helper()

	return engineFor(t, c.bc, mode, c.testArgs...)
}

// run runs the mutants of c with e.
func (c comparedRun) run(t *testing.T, e *Engine) []mutation.Result {
	t.Helper()

	results, err := e.RunAll(context.Background(), c.mutants, c.workers, c.timeout, nil)
	if err != nil {
		t.Fatalf("%s RunAll: %v", e.mode, err)
	}

	return results
}

// keys names each mutant of c by its file, position, kind and replacement.
// Mutants that share all of these are numbered in the order they were made.
func (c comparedRun) keys(t *testing.T) []string {
	t.Helper()

	keys := make([]string, len(c.mutants))
	seen := make(map[string]int, len(c.mutants))

	for i, m := range c.mutants {
		rel, err := filepath.Rel(c.dir, m.FilePath)
		if err != nil {
			t.Fatal(err)
		}

		key := fmt.Sprintf("%s:%d:%d %s: %s", filepath.ToSlash(rel), m.Line, m.Column, m.Type, m.Description)

		seen[key]++
		if n := seen[key]; n > 1 {
			key += fmt.Sprintf(" #%d", n)
		}

		keys[i] = key
	}

	return keys
}

func (c comparedRun) path() string {
	return filepath.Join("testdata", "verdicts", c.name+".txt")
}

// verdicts returns the recorded verdict of each mutant of c. It fails the test
// when a mutant has no verdict, or a verdict has no mutant.
func (c comparedRun) verdicts(t *testing.T) []mutation.Status {
	t.Helper()

	data, err := os.ReadFile(c.path())
	if err != nil {
		t.Fatalf("read the verdicts (create them with -run '^TestOverlay_' -update): %v", err)
	}

	recorded := map[string]mutation.Status{}

	for line := range strings.SplitSeq(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		status, key, ok := strings.Cut(line, " ")
		key = strings.TrimLeft(key, " ")

		if _, twice := recorded[key]; !ok || twice {
			t.Fatalf("%s: bad or repeated line %q", c.path(), line)
		}

		recorded[key] = mutation.Status(status)
	}

	keys := c.keys(t)
	out := make([]mutation.Status, len(keys))

	for i, key := range keys {
		status, ok := recorded[key]
		if !ok {
			t.Errorf("%s: no verdict for the mutant %s", c.path(), key)
		}

		out[i] = status

		delete(recorded, key)
	}

	for _, key := range slices.Sorted(maps.Keys(recorded)) {
		t.Errorf("%s: there is no mutant %s", c.path(), key)
	}

	if t.Failed() {
		t.Fatal("the mutants and the recorded verdicts differ; see -update")
	}

	return out
}

// checkOverlay runs the mutants of c with the overlay engine, which must give
// each of them exactly the recorded verdict. With -update it records them.
func checkOverlay(t *testing.T, c comparedRun) {
	t.Helper()

	results := c.run(t, c.engine(t, ModeOverlay))

	if *update {
		writeVerdicts(t, c, results)

		return
	}

	keys := c.keys(t)

	for i, want := range c.verdicts(t) {
		if got := results[i]; got.Status != want {
			t.Errorf("%s: overlay %s, recorded %s\n%s\n%s", keys[i], got.Status, want, got.Error, got.Output)
		}
	}
}

// writeVerdicts records the verdicts of results, in the order of the mutants.
func writeVerdicts(t *testing.T, c comparedRun, results []mutation.Result) {
	t.Helper()

	var b strings.Builder

	b.WriteString(verdictsHeader)

	for i, key := range c.keys(t) {
		if results[i].Status == mutation.StatusError && !c.errorIsVerdict {
			t.Fatalf("%s: an error is no verdict to record: %s\n%s", key, results[i].Error, results[i].Output)
		}

		fmt.Fprintf(&b, "%-10s %s\n", results[i].Status, key)
	}

	if err := os.MkdirAll(filepath.Dir(c.path()), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(c.path(), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}
