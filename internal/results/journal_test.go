package results

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func testEntry(id, file string, status mutation.Status) Entry {
	return Entry{ID: id, File: file, Line: 1, Status: status, InputHash: "h"}
}

func openStore(t *testing.T, path string) *Store {
	t.Helper()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func ids(s *Store) string {
	entries := s.Entries()
	out := make([]string, 0, len(entries))

	for _, e := range entries {
		out = append(out, e.ID+"="+string(e.Status))
	}

	return strings.Join(out, " ")
}

func TestAppend_IsReadBackWithoutSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)
	s := openStore(t, path)

	for _, id := range []string{"a", "b"} {
		if err := s.Append(testEntry(id, "f.go", mutation.StatusKilled)); err != nil {
			t.Fatal(err)
		}
	}

	if got, want := ids(openStore(t, path)), "a=KILLED b=KILLED"; got != want {
		t.Errorf("entries = %q, want %q", got, want)
	}
}

func TestOpen_SkipsTornAndForeignJournalLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)
	s := openStore(t, path)

	if err := s.Append(testEntry("a", "f.go", mutation.StatusKilled)); err != nil {
		t.Fatal(err)
	}

	journal := filepath.Join(filepath.Dir(path), journalName)

	f, err := os.OpenFile(journal, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	// A line of another version, then a write cut off by the death of the
	// process.
	_, _ = f.WriteString("{\"v\":1,\"id\":\"old\",\"status\":\"KILLED\"}\n{\"v\":2,\"id\":\"to")

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if err := s.Append(testEntry("b", "f.go", mutation.StatusSurvived)); err != nil {
		t.Fatal(err)
	}

	if got, want := ids(openStore(t, path)), "a=KILLED b=SURVIVED"; got != want {
		t.Errorf("entries = %q, want %q", got, want)
	}
}

func TestSave_FoldsTheJournalIntoTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)
	s := openStore(t, path)

	if err := s.Append(testEntry("a", "f.go", mutation.StatusKilled)); err != nil {
		t.Fatal(err)
	}

	orphan := filepath.Join(filepath.Dir(path), FileName+".1.tmp")
	if err := os.WriteFile(orphan, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	for _, gone := range []string{orphan, filepath.Join(filepath.Dir(path), journalName)} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", gone, err)
		}
	}

	if got, want := ids(openStore(t, path)), "a=KILLED"; got != want {
		t.Errorf("entries = %q, want %q", got, want)
	}
}

func TestSave_KeepsWhatAnotherStoreWrote(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)
	first, second := openStore(t, path), openStore(t, path)

	first.Replace([]string{"a.go"}, []Entry{testEntry("a", "a.go", mutation.StatusKilled)})

	if err := first.Save(); err != nil {
		t.Fatal(err)
	}

	if err := first.Append(testEntry("c", "c.go", mutation.StatusKilled)); err != nil {
		t.Fatal(err)
	}

	second.Replace([]string{"b.go"}, []Entry{testEntry("b", "b.go", mutation.StatusSurvived)})

	if err := second.Save(); err != nil {
		t.Fatal(err)
	}

	if got, want := ids(openStore(t, path)), "a=KILLED b=SURVIVED c=KILLED"; got != want {
		t.Errorf("entries = %q, want %q", got, want)
	}
}

func TestSave_ReplaceDropsJournaledEntriesOfItsFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)
	s := openStore(t, path)

	if err := s.Append(testEntry("gone", "a.go", mutation.StatusSurvived)); err != nil {
		t.Fatal(err)
	}

	s.Replace([]string{"a.go"}, []Entry{testEntry("a", "a.go", mutation.StatusKilled)})

	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	if got, want := ids(openStore(t, path)), "a=KILLED"; got != want {
		t.Errorf("entries = %q, want %q", got, want)
	}
}

func TestStore_ConcurrentStoresLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), Dir, FileName)

	const stores, each = 4, 25

	var wg sync.WaitGroup

	for n := range stores {
		s := openStore(t, path)

		wg.Go(func() {
			for i := range each {
				id := strconv.Itoa(n) + "-" + strconv.Itoa(i)
				if err := s.Append(testEntry(id, id+".go", mutation.StatusKilled)); err != nil {
					t.Error(err)
				}

				if i%5 == 0 {
					if err := s.Save(); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}

	wg.Wait()

	if got := len(openStore(t, path).Entries()); got != stores*each {
		t.Errorf("%d entries, want %d", got, stores*each)
	}
}

func BenchmarkAppend(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), Dir, FileName))
	if err != nil {
		b.Fatal(err)
	}

	entry := testEntry("0123456789ab", "internal/some/file.go", mutation.StatusKilled)

	for b.Loop() {
		if err := s.Append(entry); err != nil {
			b.Fatal(err)
		}
	}
}
