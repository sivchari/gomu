package schemata

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Record is what a recording run (see Plan.RecordValue) wrote down: which sites
// the program passed, how often, and on whose behalf. A site is named by its
// key, which is what Plan.Key gives for a mutant.
type Record struct {
	// Count is how often each key was passed, rounded down to a power of four:
	// the runtime writes a line each time the count quadruples.
	Count map[int]int64
	// Units maps a key to the tests, examples and fuzz targets it was passed
	// from, which the runtime reads from the stack.
	Units map[int]map[string]bool
	// Test is the keys passed from a test or an example, whichever it was.
	Test map[int]bool
	// Global is the keys passed from outside any test: an init function,
	// TestMain, or a goroutine that no test waits for. Every test may run such
	// code.
	Global map[int]bool
	// Ambiguous is the keys passed from a test whose unit the stack does not
	// give, such as a subtest that a helper function writes.
	Ambiguous map[int]bool
	// Hot is the keys passed so often that the runtime stopped saying from
	// where; within one test that says nothing about other tests.
	Hot map[int]bool
	// Descendant is the keys passed in processes the test binary started.
	Descendant map[int]bool
	// Differ is the mutant IDs, not keys, whose expression had another value
	// than the original's in the run or in a process it started (see
	// Plan.Compared).
	Differ map[int]bool
}

// ReadRecord reads the file a recording run wrote. The runtime writes a line
// as it goes, so a run that exited early or was killed leaves a complete
// record of what it did up to then; a missing first line means the binary did
// not record at all.
func ReadRecord(file string) (*Record, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, fmt.Errorf("schemata: open the record: %w", err)
	}
	defer f.Close()

	r := &Record{
		Count: map[int]int64{}, Units: map[int]map[string]bool{}, Test: map[int]bool{},
		Global: map[int]bool{}, Hot: map[int]bool{}, Ambiguous: map[int]bool{}, Descendant: map[int]bool{},
		Differ: map[int]bool{},
	}

	sc := bufio.NewScanner(f)
	first := ""

	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}

		pid, tag := fields[0], fields[1]

		if tag == "S" {
			if first == "" {
				first = pid
			}

			continue
		}

		if len(fields) < 3 {
			continue
		}

		key, err := strconv.Atoi(fields[2])
		if err != nil {
			// A line cut short by a kill.
			continue
		}

		if tag == "D" {
			r.Differ[key] = true

			continue
		}

		if first != "" && pid != first {
			r.Descendant[key] = true

			continue
		}

		r.add(tag, key, fields[3:])
	}

	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("schemata: read the record: %w", err)
	}

	if first == "" {
		return nil, errors.New("schemata: the test binary did not record (it was built without the runtime of this plan)")
	}

	return r, nil
}

// add enters a line of the first process.
func (r *Record) add(tag string, key int, rest []string) {
	switch tag {
	case "U":
		if len(rest) != 1 {
			return
		}

		if r.Units[key] == nil {
			r.Units[key] = map[string]bool{}
		}

		r.Units[key][rest[0]] = true
		r.Test[key] = true
	case "A":
		r.Ambiguous[key] = true
		r.Test[key] = true
	case "G":
		r.Global[key] = true
	case "H":
		r.Hot[key] = true
	case "N":
		if len(rest) != 1 {
			return
		}

		if n, err := strconv.ParseInt(rest[0], 10, 64); err == nil && n > r.Count[key] {
			r.Count[key] = n
		}

		return
	default:
		return
	}

	// The first pass writes its line and no count.
	r.Count[key] = max(r.Count[key], 1)
}

// Passed reports whether the run passed key at all.
func (r *Record) Passed(key int) bool {
	return r.Count[key] > 0 || r.Descendant[key]
}
