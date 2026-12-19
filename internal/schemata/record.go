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
// the program passed, and how often. A site is named by its key, which is what
// Plan.Key gives for a mutant.
type Record struct {
	// Count is how often each key was passed, rounded down to a power of two:
	// the runtime writes a line each time the count doubles.
	Count map[int]int64
	// Test and Global say where the first passes came from: a test or an
	// example, or anything else (an init function, TestMain, a goroutine that
	// no test waits for). A key may be in both.
	Test, Global map[int]bool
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

	r := &Record{Count: map[int]int64{}, Test: map[int]bool{}, Global: map[int]bool{}}

	sc := bufio.NewScanner(f)
	started := false

	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 {
			continue
		}

		if fields[0] == "S" {
			started = true

			continue
		}

		if len(fields) < 2 {
			continue
		}

		key, err := strconv.Atoi(fields[1])
		if err != nil {
			// A line cut short by a kill.
			continue
		}

		switch fields[0] {
		case "T":
			r.Test[key] = true
		case "G":
			r.Global[key] = true
		case "N":
			if len(fields) != 3 {
				continue
			}

			if n, err := strconv.ParseInt(fields[2], 10, 64); err == nil && n > r.Count[key] {
				r.Count[key] = n
			}
		}
	}

	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("schemata: read the record: %w", err)
	}

	if !started {
		return nil, errors.New("schemata: the test binary did not record (it was built without the runtime of this plan)")
	}

	return r, nil
}

// Passed reports whether the run passed key at all.
func (r *Record) Passed(key int) bool {
	return r.Count[key] > 0
}
