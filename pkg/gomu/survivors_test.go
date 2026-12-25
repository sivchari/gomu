package gomu

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// storeOfFixture writes a result store for the agent fixture with a survivor
// of Below, a mutant of Double that no test runs and a killed mutant, and
// returns the three entries.
func storeOfFixture(t *testing.T, root string) (survivor, notCovered, killed results.Entry) {
	t.Helper()

	mutants := generateFixtureMutants(t, root, "limit/limit.go")

	var entries []results.Entry

	for _, m := range mutants {
		switch {
		case m.Function == "Below" && m.Original == "<" && m.Mutated == "<=":
			survivor = results.NewEntry(root, mutation.Result{Mutant: m, Status: mutation.StatusSurvived, CoveredBy: []string{"TestBelow"}})
			entries = append(entries, survivor)
		case m.Function == "Double" && m.Original == "*" && m.Mutated == "+":
			notCovered = results.NewEntry(root, mutation.Result{Mutant: m, Status: mutation.StatusNotCovered})
			entries = append(entries, notCovered)
		case m.Function == "Below" && m.Mutated == "!=":
			killed = results.NewEntry(root, mutation.Result{Mutant: m, Status: mutation.StatusKilled, KilledBy: "TestBelow", CoveredBy: []string{"TestBelow"}})
			entries = append(entries, killed)
		}
	}

	if len(entries) != 3 {
		t.Fatalf("the fixture has %d of the three mutants it needs", len(entries))
	}

	saveEntries(t, root, entries)

	return survivor, notCovered, killed
}

func saveEntries(t *testing.T, root string, entries []results.Entry) {
	t.Helper()

	store, err := results.Open(filepath.Join(root, results.Dir, results.FileName))
	if err != nil {
		t.Fatal(err)
	}

	store.Put(entries)

	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
}

// generateFixtureMutants generates the mutants of a file of the module at
// root the way a run does.
func generateFixtureMutants(t *testing.T, root, rel string) []mutation.Mutant {
	t.Helper()

	engine, err := mutation.New()
	if err != nil {
		t.Fatal(err)
	}

	engine.SetRoot(root)

	bc, err := analysis.LoadBuildContext(root, nil, os.Environ())
	if err != nil {
		t.Fatal(err)
	}

	engine.SetBuildContext(bc)

	mutants, err := engine.GenerateMutants(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}

	return mutants
}

// survivorsOf returns what `gomu survivors` prints for the module at root,
// run from inside it.
func survivorsOf(t *testing.T, root, path, format string) (string, error) {
	t.Helper()

	t.Chdir(root)

	var out bytes.Buffer

	err := Survivors(&out, path, &SurvivorsOptions{Format: format})

	return out.String(), err
}

func TestSurvivors_TextTellsAnAgentWhatToDo(t *testing.T) {
	root := agentProject(t)
	survivor, notCovered, _ := storeOfFixture(t, root)

	got, err := survivorsOf(t, root, "./...", "text")
	if err != nil {
		t.Fatal(err)
	}

	want := `1 mutant survived: the tests still pass when the code is changed as shown. 1 mutant is in code no test runs.
For each one, add or extend a test that fails with the change and passes without it.
Do not change the code under test. Check a mutant with the command shown.

` + survivor.ID + `  limit/limit.go:5  Below  ` + survivor.Mutator + `
    4 | func Below(v, max int) bool {
  - 5 | 	return v < max
  + 5 | 	return v <= max
    6 | }
  Change: ` + "`v < max` became `v <= max`." + `
  Missing: a test where v == max (expects false).
  Tests that run this line: TestBelow
  Check: gomu run --only ` + survivor.ID + `

` + notCovered.ID + `  limit/limit.go:10  Double  ` + notCovered.Mutator + `
     9 | func Double(x int) int {
  - 10 | 	return x * 2
  + 10 | 	return x + 2
    11 | }
  Change: ` + "`x * 2` became `x + 2`." + `
  No test runs this line: add a test that calls Double.
  Check: gomu run --only ` + notCovered.ID + `
`

	if got != want {
		t.Errorf("output:\n%s\nwant:\n%s", got, want)
	}
}

func TestSurvivors_OneMutantUsesTheSingular(t *testing.T) {
	root := agentProject(t)
	survivor, notCovered, killed := storeOfFixture(t, root)

	store, err := results.Open(filepath.Join(root, results.Dir, results.FileName))
	if err != nil {
		t.Fatal(err)
	}

	notCovered.Status = mutation.StatusKilled
	store.Put([]results.Entry{notCovered})

	if err := store.Save(); err != nil {
		t.Fatal(err)
	}

	got, err := survivorsOf(t, root, "./...", "text")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(got, "1 mutant survived: the tests still pass when the code is changed as shown.\nAdd or extend a test") {
		t.Errorf("header:\n%s", got)
	}

	if strings.Contains(got, killed.ID) || strings.Contains(got, notCovered.ID) || !strings.Contains(got, survivor.ID) {
		t.Errorf("only the survivor should be listed:\n%s", got)
	}
}

func TestSurvivors_JSONHasDocumentedFields(t *testing.T) {
	root := agentProject(t)
	survivor, notCovered, _ := storeOfFixture(t, root)

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}

	if len(got) != 2 {
		t.Fatalf("%d mutants, want 2:\n%s", len(got), out)
	}

	wantKeys := []string{"after", "before", "change", "column", "command", "coveredBy", "file", "function", "id", "line", "missing", "mutated", "mutator", "original", "removed", "stale", "status"}

	for _, m := range got {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}

		slices.Sort(keys)

		if !slices.Equal(keys, wantKeys) {
			t.Errorf("fields = %v, want %v", keys, wantKeys)
		}
	}

	first := got[0]
	want := map[string]any{
		"id":        survivor.ID,
		"status":    "SURVIVED",
		"file":      "limit/limit.go",
		"line":      float64(5),
		"column":    float64(9),
		"function":  "Below",
		"mutator":   survivor.Mutator,
		"original":  "<",
		"mutated":   "<=",
		"before":    "\treturn v < max",
		"after":     "\treturn v <= max",
		"removed":   false,
		"change":    "`v < max` became `v <= max`.",
		"missing":   "a test where v == max (expects false).",
		"coveredBy": []any{"TestBelow"},
		"stale":     false,
		"command":   "gomu run --only " + survivor.ID,
	}

	if !reflect.DeepEqual(first, want) {
		t.Errorf("first mutant:\n got %v\nwant %v", first, want)
	}

	if got[1]["id"] != notCovered.ID || got[1]["status"] != "NOT_COVERED" {
		t.Errorf("second mutant = %v, want the not covered one", got[1])
	}

	if cb, ok := got[1]["coveredBy"].([]any); !ok || len(cb) != 0 {
		t.Errorf("coveredBy of a mutant no test runs = %v, want []", got[1]["coveredBy"])
	}
}

func TestSurvivors_AreGroupedByFileAndOrderedByLine(t *testing.T) {
	root := agentProject(t)
	storeOfFixture(t, root)

	writeProjectFile(t, root, "alpha/alpha.go", "package alpha\n\nfunc Neg(x int) int {\n\treturn -x\n}\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n")

	alpha := survivedEntries(t, root, "alpha/alpha.go")

	saveEntries(t, root, alpha)

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	var got []struct {
		File string `json:"file"`
		Line int    `json:"line"`
	}

	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}

	for i := 1; i < len(got); i++ {
		a, b := got[i-1], got[i]
		if a.File > b.File || (a.File == b.File && a.Line > b.Line) {
			t.Fatalf("%s:%d is listed before %s:%d", a.File, a.Line, b.File, b.Line)
		}
	}

	if got[0].File != "alpha/alpha.go" || got[len(got)-1].File != "limit/limit.go" {
		t.Errorf("files are not grouped: first %s, last %s", got[0].File, got[len(got)-1].File)
	}
}

func TestSurvivors_MarksAMutantStaleWhenItsCodeChanged(t *testing.T) {
	root := agentProject(t)
	survivor, notCovered, _ := storeOfFixture(t, root)

	// Below now compares with ">", so its "<" to "<=" mutant is gone.
	writeFile(t, filepath.Join(root, "limit", "limit.go"), strings.Replace(agentSource, "v < max", "v > max", 1))

	text, err := survivorsOf(t, root, "./...", "text")
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		survivor.ID + "  limit/limit.go:5  Below  " + survivor.Mutator + "  [stale]",
		"`gomu run`",
		"1 of them is stale",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}

	if strings.Contains(text, "--only "+survivor.ID) {
		t.Errorf("a stale mutant cannot be checked, yet a check command is shown:\n%s", text)
	}

	if !strings.Contains(text, "--only "+notCovered.ID) {
		t.Errorf("the mutant whose code is unchanged is no longer shown as current:\n%s", text)
	}

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	var got []struct {
		ID      string `json:"id"`
		Stale   bool   `json:"stale"`
		Before  string `json:"before"`
		After   string `json:"after"`
		Line    int    `json:"line"`
		Command string `json:"command"`
	}

	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}

	if len(got) != 2 {
		t.Fatalf("a stale mutant must be listed, not hidden: %s", out)
	}

	for _, m := range got {
		switch m.ID {
		case survivor.ID:
			if !m.Stale || m.Before != "" || m.After != "" || m.Line != 5 || m.Command != "gomu run" {
				t.Errorf("stale mutant = %+v", m)
			}
		case notCovered.ID:
			if m.Stale {
				t.Errorf("a mutant of unchanged code was marked stale: %+v", m)
			}
		}
	}
}

func TestSurvivors_MarksAMutantOfAMissingFileStale(t *testing.T) {
	root := agentProject(t)
	storeOfFixture(t, root)

	if err := os.Remove(filepath.Join(root, "limit", "limit.go")); err != nil {
		t.Fatal(err)
	}

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	var got []struct {
		Stale bool `json:"stale"`
	}

	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}

	if len(got) != 2 || !got[0].Stale || !got[1].Stale {
		t.Errorf("want both survivors listed as stale: %s", out)
	}
}

func TestSurvivors_WithoutResultsSaysHowToCreateThem(t *testing.T) {
	root := agentProject(t)

	_, err := survivorsOf(t, root, "./...", "text")
	if !errors.Is(err, ErrNoResults) {
		t.Fatalf("err = %v, want ErrNoResults", err)
	}

	if !strings.Contains(err.Error(), "gomu run") {
		t.Errorf("the error does not say how to create the results: %v", err)
	}
}

func TestSurvivors_NothingSurvivedSaysSo(t *testing.T) {
	root := agentProject(t)
	survivor, notCovered, _ := storeOfFixture(t, root)

	survivor.Status, notCovered.Status = mutation.StatusKilled, mutation.StatusKilled
	saveEntries(t, root, []results.Entry{survivor, notCovered})

	text, err := survivorsOf(t, root, "./...", "text")
	if err != nil {
		t.Fatal(err)
	}

	if text != "No mutants survived.\n" {
		t.Errorf("text = %q", text)
	}

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	if strings.TrimSpace(out) != "[]" {
		t.Errorf("json = %q, want []", out)
	}
}

func TestSurvivors_FiltersByPath(t *testing.T) {
	root := agentProject(t)
	storeOfFixture(t, root)

	writeProjectFile(t, root, "alpha/alpha.go", "package alpha\n\nfunc Neg(x int) int {\n\treturn -x\n}\n")

	alpha := survivedEntries(t, root, "alpha/alpha.go")

	saveEntries(t, root, alpha)

	files := func(path string) []string {
		out, err := survivorsOf(t, root, path, "json")
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}

		var got []struct {
			File string `json:"file"`
		}

		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}

		var seen []string

		for _, m := range got {
			if !slices.Contains(seen, m.File) {
				seen = append(seen, m.File)
			}
		}

		return seen
	}

	for path, want := range map[string][]string{
		"./alpha":                    {"alpha/alpha.go"},
		"limit":                      {"limit/limit.go"},
		"limit/limit.go":             {"limit/limit.go"},
		"./alpha/...":                {"alpha/alpha.go"},
		"./...":                      {"alpha/alpha.go", "limit/limit.go"},
		"":                           {"alpha/alpha.go", "limit/limit.go"},
		".":                          nil, // the root package alone holds nothing
		root + "/...":                {"alpha/alpha.go", "limit/limit.go"},
		filepath.Join(root, "limit"): {"limit/limit.go"},
	} {
		if got := files(path); !slices.Equal(got, want) {
			t.Errorf("path %q lists files %v, want %v", path, got, want)
		}
	}
}

func TestSurvivors_RejectsAnUnknownFormat(t *testing.T) {
	root := agentProject(t)
	storeOfFixture(t, root)

	if _, err := survivorsOf(t, root, "./...", "yaml"); err == nil || !strings.Contains(err.Error(), "yaml") {
		t.Errorf("err = %v, want one that names the format", err)
	}
}

func TestSurvivors_CheckCommandNamesTheModuleWhenRunFromElsewhere(t *testing.T) {
	root := agentProject(t)
	survivor, _, _ := storeOfFixture(t, root)

	t.Chdir(t.TempDir())

	var out bytes.Buffer
	if err := Survivors(&out, root+"/...", &SurvivorsOptions{Format: "text"}); err != nil {
		t.Fatal(err)
	}

	if want := "Check: gomu run --only " + survivor.ID + " " + root; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
}

// checkSurvivorsListsTheSurvivor is a case of TestRunOnly_AfterAFullRun.
func checkSurvivorsListsTheSurvivor(t *testing.T, project string, ran agentRun) {
	t.Helper()

	survivor := ran.survivor

	out, err := survivorsOf(t, project, "./...", "text")
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		survivor.ID + "  limit/limit.go:5  Below",
		"  - 5 | \treturn v < max\n  + 5 | \treturn v <= max\n",
		"Tests that run this line: TestBelow",
		"Check: gomu run --only " + survivor.ID,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestChangedLines(t *testing.T) {
	tests := []struct {
		name       string
		original   string
		mutated    string
		wantFirst  int
		wantBefore []string
		wantAfter  []string
	}{
		{
			name:       "one line changes",
			original:   "a\nb < c\nd\n",
			mutated:    "a\nb <= c\nd\n",
			wantFirst:  2,
			wantBefore: []string{"b < c"},
			wantAfter:  []string{"b <= c"},
		},
		{
			name:       "a block is emptied and the line directive is not shown",
			original:   "a\nfunc f() {\n\treturn\n}\nz\n",
			mutated:    "a\nfunc f() {}/*line :4:2*/\nz\n",
			wantFirst:  2,
			wantBefore: []string{"func f() {", "\treturn", "}"},
			wantAfter:  []string{"func f() {}"},
		},
		{
			name:       "a statement is removed",
			original:   "a\n\tx()\nb\n",
			mutated:    "a\n\nb\n",
			wantFirst:  2,
			wantBefore: []string{"\tx()"},
			wantAfter:  []string{""},
		},
		{
			name:       "a closing brace that lost its indentation still matches",
			original:   "a\n\tif x {\n\t\treturn y\n\t}\nb\n",
			mutated:    "a\n\tif x {\n\n}\nb\n",
			wantFirst:  3,
			wantBefore: []string{"\t\treturn y"},
			wantAfter:  []string{""},
		},
		{
			name:       "a change among repeated lines",
			original:   "x\nx\nx\n",
			mutated:    "x\ny\nx\n",
			wantFirst:  2,
			wantBefore: []string{"x"},
			wantAfter:  []string{"y"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first, before, after := changedLines([]byte(tt.original), []byte(tt.mutated))

			if first != tt.wantFirst || !slices.Equal(before, tt.wantBefore) || !slices.Equal(after, tt.wantAfter) {
				t.Errorf("changedLines = %d %q %q, want %d %q %q", first, before, after, tt.wantFirst, tt.wantBefore, tt.wantAfter)
			}
		})
	}
}

func TestWriteSnippet_LeavesNoTrailingWhitespace(t *testing.T) {
	var b strings.Builder

	writeSnippet(&b, &snippet{first: 9, before: []string{"\tf()  "}, after: []string{"\t"}})

	want := "  - 9 | \tf()\n  + 9 |\n"
	if b.String() != want {
		t.Errorf("snippet = %q, want %q", b.String(), want)
	}
}

// survivedEntries returns an entry for each mutant of a file, all of them
// SURVIVED.
func survivedEntries(t *testing.T, root, rel string) []results.Entry {
	t.Helper()

	mutants := generateFixtureMutants(t, root, rel)
	entries := make([]results.Entry, 0, len(mutants))

	for _, m := range mutants {
		entries = append(entries, results.NewEntry(root, mutation.Result{Mutant: m, Status: mutation.StatusSurvived}))
	}

	return entries
}

func TestSurvivors_HeaderCountsSurvivorsAndUncoveredCodeApart(t *testing.T) {
	tests := []struct {
		name       string
		survived   int
		notCovered int
		want       string
	}{
		{"both", 3, 4, "3 mutants survived: the tests still pass when the code is changed as shown. 4 mutants are in code no test runs.\nFor each one,"},
		{"survived only", 3, 0, "3 mutants survived: the tests still pass when the code is changed as shown.\nFor each one,"},
		{"uncovered only", 0, 4, "4 mutants are in code no test runs.\nFor each one,"},
		{"one of each", 1, 1, "1 mutant survived: the tests still pass when the code is changed as shown. 1 mutant is in code no test runs.\nFor each one,"},
		{"one survived", 1, 0, "1 mutant survived: the tests still pass when the code is changed as shown.\nAdd or extend"},
		{"one uncovered", 0, 1, "1 mutant is in code no test runs.\nAdd or extend"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var list []Survivor

			for range tt.survived {
				list = append(list, Survivor{Status: string(mutation.StatusSurvived)})
			}

			for range tt.notCovered {
				list = append(list, Survivor{Status: string(mutation.StatusNotCovered)})
			}

			var b strings.Builder

			writeHeader(&b, list)

			if !strings.HasPrefix(b.String(), tt.want) {
				t.Errorf("header:\n%s\nwant prefix:\n%s", b.String(), tt.want)
			}

			if strings.Contains(b.String(), " 0 mutants") {
				t.Errorf("a zero count is shown:\n%s", b.String())
			}
		})
	}
}

const helloSource = "package touch\n\nimport \"fmt\"\n\nfunc Hello() {\n\tfmt.Println(\"hello\")\n\tfmt.Println(\"bye\")\n}\n"

// removalEntry returns a SURVIVED entry for the mutant of Hello that deletes
// its statement.
func removalEntry(t *testing.T, root string) results.Entry {
	t.Helper()

	writeProjectFile(t, root, "touch/touch.go", helloSource)

	for _, m := range generateFixtureMutants(t, root, "touch/touch.go") {
		if m.MutatorLabel() == "expression_removal" && m.Line == 6 {
			return results.NewEntry(root, mutation.Result{Mutant: m, Status: mutation.StatusSurvived})
		}
	}

	t.Fatal("no expression_removal mutant for Hello")

	return results.Entry{}
}

func TestSurvivors_RemovedLineIsMarkedInText(t *testing.T) {
	root := agentProject(t)
	e := removalEntry(t, root)
	saveEntries(t, root, []results.Entry{e})

	got, err := survivorsOf(t, root, "touch", "text")
	if err != nil {
		t.Fatal(err)
	}

	want := e.ID + `  touch/touch.go:6  Hello  expression_removal
    5 | func Hello() {
  - 6 | 	fmt.Println("hello")
  + 6 | 	(line removed)
    7 | 	fmt.Println("bye")
`
	if !strings.Contains(got, want) {
		t.Errorf("output lacks:\n%s\ngot:\n%s", want, got)
	}
}

func TestSurvivors_RemovedLineIsMarkedInJSON(t *testing.T) {
	root := agentProject(t)
	e := removalEntry(t, root)
	saveEntries(t, root, []results.Entry{e})

	out, err := survivorsOf(t, root, "touch", "json")
	if err != nil {
		t.Fatal(err)
	}

	var got []struct {
		Before  string `json:"before"`
		After   string `json:"after"`
		Removed bool   `json:"removed"`
	}

	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 || got[0].Before != "\tfmt.Println(\"hello\")" || got[0].After != "" || !got[0].Removed {
		t.Errorf("got %+v, want the line before, an empty after and removed", got)
	}
}

func TestSurvivors_ChangedLineIsNotMarkedRemoved(t *testing.T) {
	root := agentProject(t)
	storeOfFixture(t, root)

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(out, `"removed": true`) {
		t.Errorf("a changed line is marked removed:\n%s", out)
	}
}

func TestIsRemoval(t *testing.T) {
	tests := []struct {
		name          string
		before, after []string
		want          bool
	}{
		{"statement replaced by a blank line", []string{"\tf()"}, []string{"\t"}, true},
		{"several lines replaced by one blank line", []string{"\tf(", "\t\tx,", "\t)"}, []string{""}, true},
		{"nothing left", []string{"\tf()"}, nil, true},
		{"line changed", []string{"\tf()"}, []string{"\tg()"}, false},
		{"block emptied", []string{"func f() {", "\treturn", "}"}, []string{"func f() {}"}, false},
		{"blank line stays blank", []string{""}, []string{""}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isRemoval(tt.before, tt.after); got != tt.want {
				t.Errorf("isRemoval(%q, %q) = %v, want %v", tt.before, tt.after, got, tt.want)
			}
		})
	}
}
