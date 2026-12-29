package results

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

func entry(id, file string, status mutation.Status) Entry {
	return Entry{ID: id, File: file, Line: 3, Mutator: "arithmetic", Original: "+", Mutated: "-", Status: status, InputHash: "h1"}
}

func TestStore_SavesAndLoadsEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".gomu", "results.json")

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	killed := entry("aaaaaaaaaaaa", "pkg/a.go", mutation.StatusKilled)
	killed.KilledBy = "TestA"
	killed.CoveredBy = []string{"TestA", "TestB"}
	killed.DurationMs = 12

	s.Replace([]string{"pkg/a.go"}, []Entry{killed})

	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	got, ok := again.Lookup("aaaaaaaaaaaa")
	if !ok {
		t.Fatal("the saved entry is gone")
	}

	if got.Status != mutation.StatusKilled || got.KilledBy != "TestA" || !slices.Equal(got.CoveredBy, killed.CoveredBy) || got.InputHash != "h1" || got.DurationMs != 12 {
		t.Errorf("entry did not survive the round trip: %+v", got)
	}
}

func TestStore_ReplaceDropsTheEntriesOfTheFilesItCovers(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "results.json"))
	if err != nil {
		t.Fatal(err)
	}

	s.Replace([]string{"a.go", "b.go"}, []Entry{
		entry("aaaaaaaaaaaa", "a.go", mutation.StatusKilled),
		entry("bbbbbbbbbbbb", "b.go", mutation.StatusSurvived),
	})

	s.Replace([]string{"a.go"}, []Entry{entry("cccccccccccc", "a.go", mutation.StatusSurvived)})

	if _, ok := s.Lookup("aaaaaaaaaaaa"); ok {
		t.Error("an entry of a replaced file is still there")
	}

	if _, ok := s.Lookup("bbbbbbbbbbbb"); !ok {
		t.Error("an entry of another file was dropped")
	}

	if _, ok := s.Lookup("cccccccccccc"); !ok {
		t.Error("the new entry is missing")
	}
}

func TestStore_IgnoresAnUnknownVersionAndOverwritesIt(t *testing.T) {
	for name, content := range map[string]string{
		"old version":     `{"version": 0, "entries": [{"id": "aaaaaaaaaaaa", "status": "KILLED"}]}`,
		"version 1":       `{"version": 1, "entries": [{"id": "aaaaaaaaaaaa", "status": "KILLED", "inputHash": "h"}]}`,
		"future version":  `{"version": 99, "entries": [{"id": "aaaaaaaaaaaa", "status": "KILLED"}]}`,
		"not json":        `<<<`,
		"history of gomu": `{"entries": {"a.go": {}}, "version": "v0.0.0"}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "results.json")

			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}

			s, err := Open(path)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}

			if _, ok := s.Lookup("aaaaaaaaaaaa"); ok {
				t.Error("an entry of an unknown version was used")
			}

			s.Replace([]string{"a.go"}, []Entry{entry("bbbbbbbbbbbb", "a.go", mutation.StatusKilled)})

			if err := s.Save(); err != nil {
				t.Fatal(err)
			}

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(string(data), "bbbbbbbbbbbb") || strings.Contains(string(data), "aaaaaaaaaaaa") {
				t.Errorf("the file was not overwritten: %s", data)
			}
		})
	}
}

func TestStore_SaveLeavesNoTemporaryFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".gomu")

	s, err := Open(filepath.Join(dir, "results.json"))
	if err != nil {
		t.Fatal(err)
	}

	s.Replace([]string{"a.go"}, []Entry{entry("aaaaaaaaaaaa", "a.go", mutation.StatusKilled)})

	for range 3 {
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
	}

	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	// The lock file stays: removing it would let two processes lock different
	// files.
	if len(files) != 2 || files[0].Name() != "results.json" || files[1].Name() != "results.lock" {
		t.Errorf("the directory holds %v, want results.json and results.lock", files)
	}
}

func TestSave_ReplacesResultsOnlyWhenChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)
	s := openStore(t, path)
	e := entry("aaaaaaaaaaaa", "a.go", mutation.StatusKilled)
	e.Functions = map[string]string{"Add": "h1"}
	e.CoveredBy = []string{"TestAdd"}
	s.Put([]Entry{e})

	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	stamp := time.Unix(1000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	again := openStore(t, path)
	again.SetAllMutants(false)
	again.Replace([]string{e.File}, []Entry{e})

	if err := again.Save(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := info.ModTime(); !got.Equal(stamp) {
		t.Errorf("unchanged results were replaced: modification time = %v, want %v", got, stamp)
	}

	e.Line++
	again.Replace([]string{e.File}, []Entry{e})

	if err := again.Save(); err != nil {
		t.Fatal(err)
	}

	if got, ok := openStore(t, path).Lookup(e.ID); !ok || got.Line != e.Line {
		t.Errorf("saved line = %d (found %v), want %d", got.Line, ok, e.Line)
	}
}

func TestReusable(t *testing.T) {
	for status, want := range map[mutation.Status]bool{
		mutation.StatusKilled:     true,
		mutation.StatusSurvived:   true,
		mutation.StatusNotCovered: true,
		mutation.StatusTimedOut:   true,
		mutation.StatusNotViable:  true,
		mutation.StatusError:      false,
		"":                        false,
	} {
		if got := Reusable(status); got != want {
			t.Errorf("Reusable(%q) = %v, want %v", status, got, want)
		}
	}
}

func TestStore_KeepsWhatAVerdictDependsOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "results.json")

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	e := entry("aaaaaaaaaaaa", "a.go", mutation.StatusSurvived)
	e.Function = "T.Add"
	e.Scope = ScopeFunction
	e.Functions = map[string]string{"T.Add": "h1", "Abs": "h2"}
	e.Tests = "t1"

	s.Replace([]string{"a.go"}, []Entry{e, entry("bbbbbbbbbbbb", "a.go", mutation.StatusKilled)})

	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	got, _ := again.Lookup("aaaaaaaaaaaa")
	if got.Scope != ScopeFunction || got.Function != "T.Add" || got.Tests != "t1" || len(got.Functions) != 2 || got.Functions["Abs"] != "h2" {
		t.Errorf("entry did not survive the round trip: %+v", got)
	}

	other, _ := again.Lookup("bbbbbbbbbbbb")
	if other.Scope != ScopePackage || other.Functions != nil {
		t.Errorf("an entry of the whole package gained a scope: %+v", other)
	}
}

func TestEntry_RefreshedFollowsTheMutantAndKeepsTheDependencies(t *testing.T) {
	e := entry("aaaaaaaaaaaa", "pkg/a.go", mutation.StatusKilled)
	e.Scope = ScopeFunction
	e.InputHash = "global"
	e.Functions = map[string]string{"F": "h"}
	e.Tests = "t"

	m := mutation.Mutant{ID: "aaaaaaaaaaaa", FilePath: filepath.Join("/mod", "pkg", "a.go"), Line: 40, Function: "F", Type: "arithmetic", Original: "+", Mutated: "-"}

	got := e.Refreshed("/mod", m)

	if got.Line != 40 || got.Function != "F" || got.File != "pkg/a.go" {
		t.Errorf("Refreshed did not follow the mutant: %+v", got)
	}

	if got.Scope != ScopeFunction || got.InputHash != "global" || got.Functions["F"] != "h" || got.Tests != "t" || got.Status != mutation.StatusKilled {
		t.Errorf("Refreshed lost what the verdict depends on: %+v", got)
	}

	if e.Line != 3 {
		t.Error("Refreshed changed the entry it was called on")
	}
}

func TestStore_PutUpdatesOnlyTheGivenEntries(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "results.json"))
	if err != nil {
		t.Fatal(err)
	}

	s.Replace([]string{"a.go"}, []Entry{
		entry("aaaaaaaaaaaa", "a.go", mutation.StatusSurvived),
		entry("bbbbbbbbbbbb", "a.go", mutation.StatusSurvived),
	})

	killed := entry("aaaaaaaaaaaa", "a.go", mutation.StatusKilled)
	killed.KilledBy = "TestKiller"

	s.Put([]Entry{killed})

	got, ok := s.Lookup("aaaaaaaaaaaa")
	if !ok || got.Status != mutation.StatusKilled || got.KilledBy != "TestKiller" {
		t.Errorf("the given entry was not updated: %+v (found %v)", got, ok)
	}

	if other, ok := s.Lookup("bbbbbbbbbbbb"); !ok || other.Status != mutation.StatusSurvived {
		t.Errorf("an entry that was not given changed: %+v (found %v)", other, ok)
	}
}

func TestStore_EntriesAreOrderedByFileThenLine(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "results.json"))
	if err != nil {
		t.Fatal(err)
	}

	b9 := entry("999999999999", "b.go", mutation.StatusSurvived)
	b9.Line = 9
	a20 := entry("222222222222", "a.go", mutation.StatusSurvived)
	a20.Line = 20
	a4 := entry("444444444444", "a.go", mutation.StatusSurvived)
	a4.Line = 4

	s.Replace([]string{"a.go", "b.go"}, []Entry{b9, a20, a4})

	got := make([]string, 0, 3)
	for _, e := range s.Entries() {
		got = append(got, e.ID)
	}

	if want := []string{"444444444444", "222222222222", "999999999999"}; !slices.Equal(got, want) {
		t.Errorf("Entries() = %v, want %v", got, want)
	}
}

func TestNewEntry_RecordsTheEnclosingFunction(t *testing.T) {
	m := mutation.Mutant{ID: "aaaaaaaaaaaa", FilePath: "/mod/pkg/a.go", Line: 7, Mutator: "arithmetic", Function: "T.Run", Original: "+", Mutated: "-"}

	got := NewEntry("/mod", mutation.Result{Mutant: m, Status: mutation.StatusSurvived})

	if got.Function != "T.Run" || got.File != "pkg/a.go" {
		t.Errorf("NewEntry() = %+v, want function T.Run in pkg/a.go", got)
	}
}

func TestStore_Drop(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)

	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	first.Put([]Entry{{ID: "a", File: "f.go"}, {ID: "b", File: "f.go"}})

	if err := first.Save(); err != nil {
		t.Fatal(err)
	}

	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	second.Drop([]string{"a"})

	// What another process stores before the Save is kept.
	first.Put([]Entry{{ID: "c", File: "f.go"}})

	if err := first.Save(); err != nil {
		t.Fatal(err)
	}

	if err := second.Save(); err != nil {
		t.Fatal(err)
	}

	got := second.Entries()
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "c" {
		t.Errorf("Entries() = %+v, want b and c", got)
	}
}

func TestStore_AdoptTakesTheOtherAsAuthorityOnItsOwnMutants(t *testing.T) {
	open := func(entries ...Entry) *Store {
		t.Helper()

		s, err := Open(filepath.Join(t.TempDir(), "results.json"))
		if err != nil {
			t.Fatal(err)
		}

		s.Put(entries)

		return s
	}

	s := open(
		entry("own-new", "a.go", mutation.StatusSurvived),
		entry("own-gone", "a.go", mutation.StatusKilled),
		entry("kept", "a.go", mutation.StatusKilled),
	)

	// The other decided own-new, own-gone (without a verdict) and own-added;
	// its entry for kept is an older one it was given.
	s.Adopt(open(
		entry("own-new", "a.go", mutation.StatusKilled),
		entry("own-added", "a.go", mutation.StatusKilled),
		entry("kept", "a.go", mutation.StatusSurvived),
		entry("added", "b.go", mutation.StatusSurvived),
	), []string{"own-new", "own-gone", "own-added"})

	got := make(map[string]mutation.Status)
	for _, e := range s.Entries() {
		got[e.ID] = e.Status
	}

	want := map[string]mutation.Status{
		"own-new":   mutation.StatusKilled,
		"own-added": mutation.StatusKilled,
		"kept":      mutation.StatusKilled,
		"added":     mutation.StatusSurvived,
	}
	if !maps.Equal(got, want) {
		t.Errorf("entries = %v, want %v", got, want)
	}
}

// What a run says about the tests of a package is kept, beside what another
// process says about another.
func TestStore_Passed(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)
	open := func() *Store {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}

		return s
	}
	save := func(s *Store) {
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
	}

	first, second := open(), open()
	first.SetPassed("a", Passed{Inputs: "h1", Reads: analysis.TestReads{Env: []string{"HOME"}, Hash: "r"}})
	second.SetPassed(".", Passed{Inputs: "h2"})
	save(first)
	save(second)

	s := open()
	if a := s.Passed("a"); a.Inputs != "h1" || !slices.Equal(a.Reads.Env, []string{"HOME"}) || a.Reads.Hash != "r" {
		t.Errorf("passed a = %+v", a)
	}

	if s.Passed(".").Inputs != "h2" || s.Passed("b").Inputs != "" {
		t.Errorf("passed . = %+v, b = %+v", s.Passed("."), s.Passed("b"))
	}

	// Verdicts that are saved leave it as it is.
	s.Put([]Entry{entry("m", "a/a.go", mutation.StatusKilled)})
	save(s)
	s.SetPassed(".", Passed{})
	save(s)

	if s = open(); s.Passed("a").Inputs != "h1" || s.Passed(".").Inputs != "" {
		t.Errorf("passed a = %+v, . = %+v, want h1 and none", s.Passed("a"), s.Passed("."))
	}
}

func TestStore_AdoptPassed(t *testing.T) {
	open := func(passed map[string]string) *Store {
		s, err := Open(filepath.Join(t.TempDir(), FileName))
		if err != nil {
			t.Fatal(err)
		}

		for pkg, hash := range passed {
			s.SetPassed(pkg, Passed{Inputs: hash})
		}

		return s
	}

	s := open(map[string]string{"own": "old", "own-silent": "new", "restored": "new"})

	// The other ran mutants of own and own-silent, and says nothing of the
	// tests of the latter. The rest it was given.
	s.AdoptPassed(open(map[string]string{"own": "new", "restored": "old", "added": "h"}), []string{"own", "own-silent"})

	for pkg, want := range map[string]string{"own": "new", "own-silent": "new", "restored": "new", "added": "h"} {
		if got := s.Passed(pkg).Inputs; got != want {
			t.Errorf("passed %s = %q, want %q", pkg, got, want)
		}
	}
}
