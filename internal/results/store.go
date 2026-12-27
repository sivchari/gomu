// Package results keeps the verdict of each mutant between runs, so that a
// mutant whose package has not changed is not run again.
package results

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

// Scopes say what an entry's InputHash covers.
const (
	// ScopePackage is the scope of an entry whose verdict is kept only while
	// nothing in the package and what it is built with has changed: its
	// InputHash is the hash of all of that.
	ScopePackage = ""
	// ScopeFunction is the scope of an entry whose verdict is kept while the
	// package's global inputs are as they were and so are the functions listed
	// in Functions.
	ScopeFunction = "function"
)

const (
	// Version is the version of the file format. A file of another version is
	// ignored and overwritten.
	//
	// Version 2 added the function an entry belongs to and, for an entry that
	// follows functions rather than the whole package, the functions it
	// depends on.
	Version = 2
	// Dir is the directory of a module that holds the results.
	Dir = ".gomu"
	// FileName is the name of the results file inside Dir.
	FileName = "results.json"
)

// Entry is what is known about one mutant from the run that decided it.
type Entry struct {
	ID   string `json:"id"`
	File string `json:"file"` // relative to the module root, with slashes
	Line int    `json:"line"`
	// Function is the function that holds the mutant, "Name" or "Recv.Name";
	// it is empty outside any function.
	Function string          `json:"function,omitempty"`
	Mutator  string          `json:"mutator"`
	Original string          `json:"original"`
	Mutated  string          `json:"mutated"`
	Status   mutation.Status `json:"status"`
	// KilledBy is the test that killed the mutant. A later run that has to run
	// the mutant again runs this test first.
	KilledBy  string   `json:"killedBy,omitempty"`
	CoveredBy []string `json:"coveredBy,omitempty"`
	// Scope is ScopePackage or ScopeFunction.
	Scope string `json:"scope,omitempty"`
	// InputHash is the hash of what decided the verdict when it was decided
	// (see analysis.PackageInputs): all of the package's inputs for
	// ScopePackage, its global inputs for ScopeFunction.
	InputHash string `json:"inputHash"`
	// Functions maps each function the verdict depends on to its hash then:
	// every function the tests that run the mutant entered, and the function
	// that holds it. Only a ScopeFunction entry has any.
	Functions map[string]string `json:"functions,omitempty"`
	// Tests is the hash of the package's test functions then. A mutant that
	// survived or was not covered stays so only while it is unchanged, since a
	// test that is added or edited might kill it. Only a ScopeFunction entry has
	// it.
	Tests      string `json:"tests,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	// MinimalSet says that the run that decided the verdict generated the
	// minimal set of mutants. It is false for one that generated every
	// replacement operator, as every run did before there was a minimal set.
	MinimalSet bool `json:"minimalSet,omitempty"`
	// Answers is what the tests of the packages that import the mutated one
	// said, by import path, of a mutant that survived its own package's tests
	// or that none of them runs. Status stays what those tests say: an answer
	// is added to it (see Combine) and holds only while its importer is as it
	// was.
	Answers map[string]Answer `json:"importers,omitempty"`
}

// Answer is what the tests of one importing package said of a mutant. A run
// that could not judge gives none.
type Answer struct {
	// InputHash is analysis.PackageInputs.Whole of the importer then, which
	// covers its tests and all it imports, the mutated package included.
	InputHash string          `json:"inputHash"`
	Status    mutation.Status `json:"status"`
	KilledBy  string          `json:"killedBy,omitempty"`
	CoveredBy []string        `json:"coveredBy,omitempty"`
	// Error says why a TIMED_OUT run was stopped.
	Error string `json:"error,omitempty"`
}

// Caught reports whether the importer's tests killed the mutant or did not end
// with it.
func (a Answer) Caught() bool {
	return a.Status == mutation.StatusKilled || a.Status == mutation.StatusTimedOut
}

// Combine returns own, the verdict of a mutant by the tests of its own package,
// with the answers of the importers added. The first importer, by import path,
// that caught a mutant that those tests missed decides; one that only ran it
// makes it covered. Tests of importers are listed with their import path.
func Combine(own mutation.Result, answers map[string]Answer) mutation.Result {
	if own.Status != mutation.StatusSurvived && own.Status != mutation.StatusNotCovered {
		return own
	}

	for _, importer := range slices.Sorted(maps.Keys(answers)) {
		answer := answers[importer]

		covered := make([]string, len(answer.CoveredBy))
		for i, test := range answer.CoveredBy {
			covered[i] = importer + "." + test
		}

		if answer.Caught() {
			own.Status, own.KilledIn, own.KilledBy = answer.Status, importer, answer.KilledBy
			own.CoveredBy, own.Error, own.Output = covered, answer.Error, ""

			return own
		}

		if answer.Status == mutation.StatusSurvived {
			own.Status = mutation.StatusSurvived
			own.CoveredBy = slices.Concat(own.CoveredBy, covered)
		}
	}

	return own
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

// NewEntry returns the entry of result, the verdict of a mutant. root is the
// module root. The caller sets what the verdict depends on: Scope, InputHash,
// Functions and Tests.
func NewEntry(root string, result mutation.Result) Entry {
	m := result.Mutant

	return Entry{
		ID:         m.ID,
		File:       Relative(root, m.FilePath),
		Line:       m.Line,
		Function:   m.Function,
		Mutator:    m.MutatorLabel(),
		Original:   m.Original,
		Mutated:    m.Mutated,
		Status:     result.Status,
		KilledBy:   result.KilledBy,
		CoveredBy:  result.CoveredBy,
		DurationMs: result.ExecutionTime,
	}
}

// Refreshed returns e as it is for the mutant m, which is the mutant e was
// stored for as it is now: it may have moved within its file. What the verdict
// depends on is kept.
func (e Entry) Refreshed(root string, m mutation.Mutant) Entry {
	e.File = Relative(root, m.FilePath)
	e.Line = m.Line
	e.Function = m.Function
	e.Mutator = m.MutatorLabel()
	e.Original = m.Original
	e.Mutated = m.Mutated

	return e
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

// Passed is what the tests of a package last passed with, without any mutation.
type Passed struct {
	// Inputs is the hash of all of the package's inputs then
	// (analysis.PackageInputs.Whole).
	Inputs string `json:"inputs"`
	// Reads is what the tests asked for that those do not cover.
	Reads analysis.TestReads `json:"reads"`
}

// Store is the results file of a module, held in memory.
type Store struct {
	path string

	mu   sync.Mutex
	byID map[string]Entry
	// allMutants is the mutant set of the last run that decided whole files.
	allMutants bool
	// passed is storedFile.Passed.
	passed map[string]Passed
	// changes is what was done since the last Save, which the next one applies
	// to what is on disk then; setAll says that allMutants is part of it.
	changes []change
	setAll  bool
}

// change is one call of Replace, of Put (without files), of Drop or of
// SetPassed (with pkg, and without Inputs to forget).
type change struct {
	files   []string
	entries []Entry
	drop    []string
	pkg     string
	passed  Passed
}

func (c change) apply(byID map[string]Entry, passed map[string]Passed) {
	switch {
	case c.pkg == "":
	case c.passed.Inputs == "":
		delete(passed, c.pkg)
	default:
		passed[c.pkg] = c.passed
	}

	for id, e := range byID {
		if slices.Contains(c.files, e.File) {
			delete(byID, id)
		}
	}

	for _, e := range c.entries {
		byID[e.ID] = e
	}

	for _, id := range c.drop {
		delete(byID, id)
	}
}

// storedFile is the content of the results file.
type storedFile struct {
	Version int `json:"version"`
	// AllMutants says that the last run that decided whole files generated
	// every replacement operator, not only the minimal set.
	AllMutants bool    `json:"allMutants,omitempty"`
	Entries    []Entry `json:"entries"`
	// Passed maps a package directory, relative to the module root, to what its
	// tests last passed with.
	Passed map[string]Passed `json:"passed,omitempty"`
}

// Open reads the results file at path, and the verdicts of a run that did not
// get to save them. A file that is missing, is not JSON, or has another version
// holds nothing that can be used, and the next Save overwrites it.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	dir := filepath.Dir(path)

	load := func() error {
		file, byID, err := read(path)
		s.allMutants, s.byID, s.passed = file.AllMutants, byID, file.Passed

		return err
	}

	// Looking at results creates nothing, and a module that cannot be written
	// can still be read.
	var err error
	if _, statErr := os.Stat(dir); statErr != nil {
		err = load()
	} else if unlock, lockErr := lockFile(filepath.Join(dir, lockName)); lockErr != nil {
		err = load()
	} else {
		err = load()

		unlock()
	}

	if err != nil {
		return nil, err
	}

	return s, nil
}

// decode returns the content of a results file, or an empty one when the data
// is not a results file of this version.
func decode(data []byte) storedFile {
	var file storedFile

	if json.Unmarshal(data, &file) != nil || file.Version != Version {
		return storedFile{}
	}

	return file
}

// AllMutants reports whether the last run that decided whole files generated
// every replacement operator (see SetAllMutants). Entries of files that run did
// not look at may come from the other set.
func (s *Store) AllMutants() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.allMutants
}

// SetAllMutants records which mutant set the run that writes the store
// generates.
func (s *Store) SetAllMutants(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.allMutants = on
	s.setAll = true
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
	s.record(change{files: slices.Clone(files), entries: entries})
}

// Drop removes the entries with the given IDs.
func (s *Store) Drop(ids []string) {
	s.record(change{drop: slices.Clone(ids)})
}

// Put adds the given entries, replacing those with the same ID, and leaves all
// other entries alone. Replace is for a run that decided every mutant of a
// file; Put is for one that decided only some of them.
func (s *Store) Put(entries []Entry) {
	s.record(change{entries: entries})
}

// Adopt takes into s what other holds. other is the authority on the mutants
// in own, which it decided: s gets its entry for each of them, or none where
// other has none. Of the other mutants s gets the entries it does not have.
func (s *Store) Adopt(other *Store, own []string) {
	owned := make(map[string]bool, len(own))
	for _, id := range own {
		owned[id] = true
	}

	var add []Entry

	for _, e := range other.Entries() {
		if _, ok := s.Lookup(e.ID); !ok || owned[e.ID] {
			add = append(add, e)
		}
	}

	var gone []string

	for _, id := range own {
		if _, ok := other.Lookup(id); !ok {
			gone = append(gone, id)
		}
	}

	s.Put(add)
	s.Drop(gone)
}

// Passed returns what the tests of the package in pkg, a directory relative to
// the module root, last passed with; its Inputs are "" if nothing is recorded.
func (s *Store) Passed(pkg string) Passed {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.passed[pkg]
}

// SetPassed records what the tests of the package in pkg passed with, or, for
// a Passed without Inputs, forgets that they passed.
func (s *Store) SetPassed(pkg string, passed Passed) {
	s.record(change{pkg: pkg, passed: passed})
}

// AdoptPassed takes into s what other says of passed tests. For the packages in
// own, whose mutants other decided, that replaces what s has; of the others s
// gets what it does not have.
func (s *Store) AdoptPassed(other *Store, own []string) {
	other.mu.Lock()
	passed := maps.Clone(other.passed)
	other.mu.Unlock()

	for pkg, p := range passed {
		if s.Passed(pkg).Inputs == "" || slices.Contains(own, pkg) {
			s.SetPassed(pkg, p)
		}
	}
}

func (s *Store) record(c change) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c.apply(s.byID, s.passed)
	s.changes = append(s.changes, c)
}

// Entries returns all entries, ordered by file, line and ID.
func (s *Store) Entries() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.sortedLocked()
}

func (s *Store) sortedLocked() []Entry {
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

	return entries
}

// Save writes the store to its file, keeping what other processes have written
// since it was read. The file is written to a temporary file first and renamed
// over the old one, so an interrupted write never leaves a file that is half of
// one.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("failed to create %s: %w", dir, err)
	}

	return locked(dir, func() error {
		file, byID, err := read(s.path)
		if err != nil {
			return err
		}

		for _, c := range s.changes {
			c.apply(byID, file.Passed)
		}

		s.byID, s.passed = byID, file.Passed

		if !s.setAll {
			s.allMutants = file.AllMutants
		}

		if err := s.writeLocked(dir); err != nil {
			return err
		}

		s.changes, s.setAll = nil, false

		return removeLeftovers(dir)
	})
}

// writeLocked replaces the results file with what the store holds.
func (s *Store) writeLocked(dir string) error {
	file := storedFile{Version: Version, AllMutants: s.allMutants, Entries: s.sortedLocked(), Passed: s.passed}

	data, err := json.MarshalIndent(file, "", " ")
	if err != nil {
		return fmt.Errorf("failed to marshal the results: %w", err)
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
