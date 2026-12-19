// Package results keeps the verdict of each mutant between runs, so that a
// mutant whose package has not changed is not run again.
package results

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/sivchari/gomu/internal/mutation"
)

const (
	// Version is the version of the file format. A file of another version is
	// ignored and overwritten.
	Version = 1
	// Dir is the directory of a module that holds the results.
	Dir = ".gomu"
	// FileName is the name of the results file inside Dir.
	FileName = "results.json"
)

// Entry is what is known about one mutant from the run that decided it.
type Entry struct {
	ID       string          `json:"id"`
	File     string          `json:"file"` // relative to the module root, with slashes
	Line     int             `json:"line"`
	Mutator  string          `json:"mutator"`
	Original string          `json:"original"`
	Mutated  string          `json:"mutated"`
	Status   mutation.Status `json:"status"`
	// KilledBy is the test that killed the mutant. A later run that has to run
	// the mutant again runs this test first.
	KilledBy  string   `json:"killedBy,omitempty"`
	CoveredBy []string `json:"coveredBy,omitempty"`
	// InputHash is the hash of everything that decided the verdict (see
	// analysis.InputHasher) when it was decided.
	InputHash  string `json:"inputHash"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// Reusable reports whether a verdict of this status may be taken over by a
// later run. An ERROR says that nothing was decided, so it is never reused.
func Reusable(status mutation.Status) bool {
	switch status {
	case mutation.StatusKilled, mutation.StatusSurvived, mutation.StatusNotCovered,
		mutation.StatusTimedOut, mutation.StatusNotViable:
		return true
	case mutation.StatusError:
		return false
	}

	return false
}

// Relative returns path relative to root, with slashes. A path outside root is
// returned as it is.
func Relative(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(path)
	}

	return filepath.ToSlash(rel)
}

// NewEntry returns the entry of result, the verdict of a mutant whose package
// had the input hash inputHash. root is the module root.
func NewEntry(root string, result mutation.Result, inputHash string) Entry {
	m := result.Mutant

	return Entry{
		ID:         m.ID,
		File:       Relative(root, m.FilePath),
		Line:       m.Line,
		Mutator:    m.MutatorLabel(),
		Original:   m.Original,
		Mutated:    m.Mutated,
		Status:     result.Status,
		KilledBy:   result.KilledBy,
		CoveredBy:  result.CoveredBy,
		InputHash:  inputHash,
		DurationMs: result.ExecutionTime,
	}
}

// Result returns the result of mutant m as the entry stored it, marked as
// reused.
func (e Entry) Result(m mutation.Mutant) mutation.Result {
	return mutation.Result{
		Mutant:        m,
		Status:        e.Status,
		ExecutionTime: e.DurationMs,
		KilledBy:      e.KilledBy,
		CoveredBy:     e.CoveredBy,
		Reused:        true,
	}
}

// Store is the results file of a module, held in memory.
type Store struct {
	path string

	mu   sync.Mutex
	byID map[string]Entry
}

// storedFile is the content of the results file.
type storedFile struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

// Open reads the results file at path. A file that is missing, is not JSON, or
// has another version holds nothing that can be used, and the store starts
// empty; the next Save overwrites it.
func Open(path string) (*Store, error) {
	s := &Store{path: path, byID: make(map[string]Entry)}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}

		return nil, fmt.Errorf("failed to read the results: %w", err)
	}

	for _, e := range decode(data) {
		s.byID[e.ID] = e
	}

	return s, nil
}

// decode returns the entries of a results file, or none when the data is not
// a results file of this version.
func decode(data []byte) []Entry {
	var file storedFile

	if json.Unmarshal(data, &file) != nil || file.Version != Version {
		return nil
	}

	return file.Entries
}

// Lookup returns the entry of the mutant with the given ID.
func (s *Store) Lookup(id string) (Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, ok := s.byID[id]

	return e, ok
}

// Replace removes the entries of the given files and adds entries in their
// place, so that a mutant that no longer exists does not stay behind. Entries
// of other files are kept.
func (s *Store) Replace(files []string, entries []Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for id, e := range s.byID {
		if slices.Contains(files, e.File) {
			delete(s.byID, id)
		}
	}

	for _, e := range entries {
		s.byID[e.ID] = e
	}
}

// Save writes the store to its file. The file is written to a temporary file
// first and renamed over the old one, so an interrupted write never leaves a
// file that is half of one.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries := make([]Entry, 0, len(s.byID))
	for _, e := range s.byID {
		entries = append(entries, e)
	}

	slices.SortFunc(entries, func(a, b Entry) int {
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}

		if a.Line != b.Line {
			return a.Line - b.Line
		}

		return strings.Compare(a.ID, b.ID)
	})

	data, err := json.MarshalIndent(storedFile{Version: Version, Entries: entries}, "", " ")
	if err != nil {
		return fmt.Errorf("failed to marshal the results: %w", err)
	}

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("failed to create %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, FileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create a temporary results file: %w", err)
	}

	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		_ = os.Remove(tmp.Name())

		return fmt.Errorf("failed to write the results: %w", err)
	}

	if err := os.Rename(tmp.Name(), s.path); err != nil {
		_ = os.Remove(tmp.Name())

		return fmt.Errorf("failed to replace the results: %w", err)
	}

	return nil
}
