package results

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

	if len(files) != 1 || files[0].Name() != "results.json" {
		t.Errorf("the directory holds %v, want only results.json", files)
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
