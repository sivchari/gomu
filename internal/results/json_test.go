package results

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// awkward holds what JSON writers disagree on.
const awkward = "<a>&</a> \"q\" é 🧬 \u2028\u2029\t\n\x00\x7f"

// storedEntries has an entry with every field set and one with none but the ID,
// which orders them.
func storedEntries() []Entry {
	return []Entry{
		{ID: "zero"},
		{
			ID: "full", File: "é/<a>.go", Line: 12, Function: "T.F", Mutator: "arithmetic",
			Original: awkward, Mutated: awkward, Status: mutation.StatusKilled, KilledBy: "TestA",
			CoveredBy: []string{"TestA", "TestB"}, Scope: ScopeFunction, InputHash: "ih",
			Functions: map[string]string{"z": "1", "a": "2", "T.F": "3", "é": "4"}, Tests: "th",
			DurationMs: 42,
		},
	}
}

func storedPassed() map[string]Passed {
	return map[string]Passed{
		"z": {Inputs: "h", Reads: analysis.TestReads{Env: []string{"A"}, Stats: []string{"s"}, Opens: []string{"o"}, Hash: "x"}},
		"a": {Inputs: "i"},
		"é": {Inputs: "j", Reads: analysis.TestReads{Env: []string{}}},
		"<": {Inputs: "k"},
	}
}

// newStore returns a store of an empty module.
func newStore(t *testing.T) (*Store, string) {
	t.Helper()

	dir := filepath.Join(t.TempDir(), Dir)

	s, err := Open(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	return s, dir
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// The files in testdata were written with encoding/json. An earlier gomu wrote
// them, so they are not to be regenerated: they are what has to be read.
func TestSave_Bytes(t *testing.T) {
	t.Parallel()

	s, dir := newStore(t)
	s.Put(storedEntries())

	for pkg, p := range storedPassed() {
		s.SetPassed(pkg, p)
	}

	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	want := strings.NewReplacer(" \"allMutants\": true,\n", "", ",\n   \"minimalSet\": true", "").
		Replace(readFile(t, "testdata/results.json"))
	if diff := cmp.Diff(want, readFile(t, filepath.Join(dir, FileName))); diff != "" {
		t.Errorf("results file (-want +got):\n%s", diff)
	}
}

func TestSave_BytesOfAnEmptyStore(t *testing.T) {
	t.Parallel()

	s, dir := newStore(t)
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	want := "{\n \"version\": 2,\n \"entries\": []\n}"
	if got := readFile(t, filepath.Join(dir, FileName)); got != want {
		t.Errorf("results file = %q, want %q", got, want)
	}
}

func TestAppend_Bytes(t *testing.T) {
	t.Parallel()

	s, dir := newStore(t)

	for _, e := range storedEntries() {
		if err := s.Append(e); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}

	want := strings.ReplaceAll(readFile(t, "testdata/results.journal"), `,"minimalSet":true`, "")
	if diff := cmp.Diff(want, readFile(t, filepath.Join(dir, journalName))); diff != "" {
		t.Errorf("journal (-want +got):\n%s", diff)
	}
}

func TestOpen_ReadsFilesOfEncodingJSON(t *testing.T) {
	t.Parallel()

	want := []Entry{storedEntries()[0], storedEntries()[1]}

	for _, name := range []string{FileName, journalName} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, name), []byte(readFile(t, filepath.Join("testdata", name))), 0o600); err != nil {
				t.Fatal(err)
			}

			s, err := Open(filepath.Join(dir, FileName))
			if err != nil {
				t.Fatalf("Open: %v", err)
			}

			if diff := cmp.Diff(want, s.Entries()); diff != "" {
				t.Errorf("entries (-want +got):\n%s", diff)
			}

			if name != FileName {
				return
			}

			for pkg, p := range storedPassed() {
				// An empty list is left out of the file.
				if len(p.Reads.Env) == 0 {
					p.Reads.Env = nil
				}

				if diff := cmp.Diff(p, s.Passed(pkg)); diff != "" {
					t.Errorf("Passed(%q) (-want +got):\n%s", pkg, diff)
				}
			}
		})
	}
}

// A mutant of a string literal and the name of a directory may hold any bytes.
// No verdict is lost over that.
func TestSave_InvalidUTF8(t *testing.T) {
	t.Parallel()

	const invalid = "a\xff\xfeb \xed\xa0\x80"

	s, dir := newStore(t)

	if err := s.Append(Entry{ID: "1", File: "d\xff/a.go", Original: invalid, Mutated: invalid, Status: mutation.StatusSurvived}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// The two names are the same once their invalid bytes are replaced.
	s.SetPassed("d\xff", Passed{Inputs: "h"})
	s.SetPassed("d\xfe", Passed{Inputs: "h"})

	for _, step := range []string{"journal", "results file"} {
		reopened, err := Open(filepath.Join(dir, FileName))
		if err != nil {
			t.Fatalf("%s: Open: %v", step, err)
		}

		e, ok := reopened.Lookup("1")
		if want := string([]rune(invalid)); !ok || e.Original != want || e.Mutated != want {
			t.Fatalf("%s: entry = %+v, %v", step, e, ok)
		}

		if step == "results file" && reopened.Passed("d\ufffd").Inputs != "h" {
			t.Errorf("%s: what passed is lost", step)
		}

		if err := s.Save(); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
}
