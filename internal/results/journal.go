package results

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
)

// The verdicts of a run that is not over are appended, one JSON object per
// line, to a journal next to the results file. Save folds the journal into the
// results file. Every access to either holds the lock file, so that several
// gomu processes of one module keep each other's verdicts.
const (
	journalName = "results.journal"
	lockName    = "results.lock"
)

// journalLine is one line of the journal.
type journalLine struct {
	Version int `json:"v"`
	Entry
}

// Append adds the verdict of one mutant and writes it to disk at once, so that
// it outlives a run that is killed before its next Save.
func (s *Store) Append(e Entry) error {
	line, err := json.Marshal(journalLine{Version: Version, Entry: e}, jsonopt.Write)
	if err != nil {
		return fmt.Errorf("failed to marshal the result: %w", err)
	}

	s.Put([]Entry{e})

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("failed to create %s: %w", dir, err)
	}

	return locked(dir, func() error {
		f, err := os.OpenFile(filepath.Join(dir, journalName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("failed to open the journal: %w", err)
		}

		// One write, which the death of the process cannot take back. The
		// leading newline ends a line that an earlier death cut off.
		_, writeErr := f.Write(append(append([]byte{'\n'}, line...), '\n'))
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return fmt.Errorf("failed to write the journal: %w", err)
		}

		return nil
	})
}

// read returns what the results file at path and its journal hold. The caller
// holds the lock.
func read(path string) (storedFile, map[string]Entry, error) {
	var file storedFile

	data, err := os.ReadFile(path)

	switch {
	case err == nil:
		file = decode(data)
	case !errors.Is(err, os.ErrNotExist):
		return file, nil, fmt.Errorf("failed to read the results: %w", err)
	}

	if file.Passed == nil {
		file.Passed = make(map[string]Passed)
	}

	byID := make(map[string]Entry, len(file.Entries))
	for _, e := range file.Entries {
		byID[e.ID] = e
	}

	journal, err := os.ReadFile(filepath.Join(filepath.Dir(path), journalName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return file, nil, fmt.Errorf("failed to read the journal: %w", err)
	}

	for line := range bytes.SplitSeq(journal, []byte{'\n'}) {
		var l journalLine

		// A line that was cut off is not JSON.
		if json.Unmarshal(line, &l, jsonopt.Read) == nil && l.Version == Version && l.ID != "" {
			byID[l.ID] = l.Entry
		}
	}

	return file, byID, nil
}

// removeLeftovers removes the journal, which the results file now holds, and
// the temporary files of writers that died. The caller holds the lock.
func removeLeftovers(dir string) error {
	orphans, err := filepath.Glob(filepath.Join(dir, FileName+".*.tmp"))
	if err != nil {
		return fmt.Errorf("failed to list temporary results files: %w", err)
	}

	for _, orphan := range orphans {
		_ = os.Remove(orphan)
	}

	if err := os.Remove(filepath.Join(dir, journalName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to remove the journal: %w", err)
	}

	return nil
}

// locked calls fn while this process holds the lock of the results in dir.
// The operating system releases the lock of a process that dies.
func locked(dir string, fn func() error) error {
	unlock, err := lockFile(filepath.Join(dir, lockName))
	if err != nil {
		return fmt.Errorf("failed to lock the results: %w", err)
	}

	defer unlock()

	return fn()
}
