package gomu

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

func TestSurvivors_BlockHasChangeAndMissingLines(t *testing.T) {
	root := agentProject(t)
	survivor, notCovered, _ := storeOfFixture(t, root)

	text, err := survivorsOf(t, root, "./...", "text")
	if err != nil {
		t.Fatal(err)
	}

	survivorBlock := survivor.ID + `  limit/limit.go:5  Below  ` + survivor.Mutator + `
    4 | func Below(v, max int) bool {
  - 5 | 	return v < max
  + 5 | 	return v <= max
    6 | }
  Change: ` + "`v < max` became `v <= max`." + `
  Missing: a test where v == max (expects false).
  Tests that run this line: TestBelow
  Check: gomu run --only ` + survivor.ID + "\n"

	if !strings.Contains(text, survivorBlock) {
		t.Errorf("output lacks:\n%s\ngot:\n%s", survivorBlock, text)
	}

	// A mutant in code no test runs has a Change line and no Missing line.
	notCoveredBlock := `    11 | }
  Change: ` + "`x * 2` became `x + 2`." + `
  No test runs this line: add a test that calls Double.
  Check: gomu run --only ` + notCovered.ID + "\n"

	if !strings.Contains(text, notCoveredBlock) {
		t.Errorf("output lacks:\n%s\ngot:\n%s", notCoveredBlock, text)
	}
}

func TestSurvivors_JSONHasChangeAndMissing(t *testing.T) {
	root := agentProject(t)
	survivor, notCovered, _ := storeOfFixture(t, root)

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	var got []struct {
		ID      string `json:"id"`
		Change  string `json:"change"`
		Missing string `json:"missing"`
	}

	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}

	for _, m := range got {
		switch m.ID {
		case survivor.ID:
			if m.Change != "`v < max` became `v <= max`." || m.Missing != "a test where v == max (expects false)." {
				t.Errorf("survivor hint = %+v", m)
			}
		case notCovered.ID:
			if m.Change != "`x * 2` became `x + 2`." || m.Missing != "" {
				t.Errorf("not covered hint = %+v, want a change and no missing", m)
			}
		}
	}
}

func TestSurvivors_StaleMutantHasNoHint(t *testing.T) {
	root := agentProject(t)
	survivor, _, _ := storeOfFixture(t, root)

	writeFile(t, filepath.Join(root, "limit", "limit.go"), strings.Replace(agentSource, "v < max", "v > max", 1))

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	var got []struct {
		ID      string `json:"id"`
		Change  string `json:"change"`
		Missing string `json:"missing"`
	}

	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}

	for _, m := range got {
		if m.ID == survivor.ID && (m.Change != "" || m.Missing != "") {
			t.Errorf("a stale mutant has a hint: %+v", m)
		}
	}
}

const bigBlockSource = `package big

func Big(m map[string]int) {
	m["a"] = 1
	m["b"] = 2
	m["c"] = 3
	m["d"] = 4
	m["e"] = 5
	m["f"] = 6
	m["g"] = 7
	m["h"] = 8
	m["i"] = 9
	m["j"] = 10
}

func Pick(k string) int {
	var r int

	switch k {
	case "x":
		r = 1
		r++
	default:
		r = 2
	}

	return r
}
`

func TestSurvivors_LongRemovedBlockIsCutAfterEightLines(t *testing.T) {
	root := agentProject(t)
	writeProjectFile(t, root, "big/big.go", bigBlockSource)

	var entry results.Entry

	for _, m := range generateFixtureMutants(t, root, "big/big.go") {
		if m.Type == typeEmptyBlock && m.Function == "Big" {
			entry = results.NewEntry(root, mutation.Result{Mutant: m, Status: mutation.StatusSurvived})
		}
	}

	if entry.ID == "" {
		t.Fatal("no empty_block mutant of Big")
	}

	saveEntries(t, root, []results.Entry{entry})

	got, err := survivorsOf(t, root, "big", "text")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(got, "... (2 more lines)") || strings.Contains(got, `m["i"]`) {
		t.Errorf("block is not cut after eight lines:\n%s", got)
	}

	if n := len(regexp.MustCompile(`(?m)^  - +\d+ \|`).FindAllString(got, -1)); n != 8 {
		t.Errorf("want eight - lines, got %d:\n%s", n, got)
	}

	if !strings.Contains(got, "Change: the block is emptied.") {
		t.Errorf("no change line:\n%s", got)
	}

	// The JSON keeps every line.
	out, err := survivorsOf(t, root, "big", "json")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out, `m[\"j\"] = 10`) {
		t.Errorf("JSON before lacks the last line:\n%s", out)
	}
}

func TestSurvivors_RemovedCaseBodyIsMarked(t *testing.T) {
	root := agentProject(t)
	writeProjectFile(t, root, "big/big.go", bigBlockSource)

	var entry results.Entry

	for _, m := range generateFixtureMutants(t, root, "big/big.go") {
		if m.Type == typeSwitchCaseBody && m.Original == `case "x"` {
			entry = results.NewEntry(root, mutation.Result{Mutant: m, Status: mutation.StatusSurvived})
		}
	}

	if entry.ID == "" {
		t.Fatal("no case body mutant")
	}

	saveEntries(t, root, []results.Entry{entry})

	got, err := survivorsOf(t, root, "big", "text")
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"(case body removed)", "Change: the body of `case \"x\":` is removed."} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}

	if strings.Contains(got, "(lines removed)") || strings.Contains(got, "(line removed)") {
		t.Errorf("the generic marker is used for a case body:\n%s", got)
	}
}

const ifBlockSource = `package ifblock

func Describe(n int) string {
	if n == 0 {
		return "none"
	}

	return ""
}
`

func TestSurvivors_EmptiedNestedBlockIsShownAsARemovedLine(t *testing.T) {
	root := agentProject(t)
	writeProjectFile(t, root, "ifblock/ifblock.go", ifBlockSource)

	var entry results.Entry

	for _, m := range generateFixtureMutants(t, root, "ifblock/ifblock.go") {
		if m.Type == typeEmptyBlock && m.Line == 4 {
			entry = results.NewEntry(root, mutation.Result{Mutant: m, Status: mutation.StatusSurvived})
		}
	}

	if entry.ID == "" {
		t.Fatal("no empty_block mutant of the if block")
	}

	saveEntries(t, root, []results.Entry{entry})

	got, err := survivorsOf(t, root, "ifblock", "text")
	if err != nil {
		t.Fatal(err)
	}

	want := `    4 | 	if n == 0 {
  - 5 | 		return "none"
  + 5 | 		(line removed)
    6 | 	}
`
	if !strings.Contains(got, want) {
		t.Errorf("output lacks:\n%s\ngot:\n%s", want, got)
	}
}
