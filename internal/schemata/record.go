package schemata

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Record holds the keys a recording run passed, and the tests it attributed
// to mutant sites in the original process.
type Record struct {
	passed map[int]bool
	// Units maps a mutant site to its tests, examples and fuzz targets.
	Units map[int]map[string]bool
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
		passed: map[int]bool{},
		Units:  map[int]map[string]bool{},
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

		pass := tag == "P" && len(fields) == 3
		unit := tag == "U" && len(fields) == 4

		if first == "" || !pass && !unit {
			continue
		}

		key, err := strconv.Atoi(fields[2])
		if err != nil {
			// A line cut short by a kill.
			continue
		}

		r.passed[key] = true

		if unit && pid == first {
			if r.Units[key] == nil {
				r.Units[key] = map[string]bool{}
			}

			r.Units[key][fields[3]] = true
		}
	}

	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("schemata: read the record: %w", err)
	}

	if first == "" {
		return nil, errors.New("schemata: the test binary did not record (it was built without the runtime of this plan)")
	}

	return r, nil
}

// Passed reports whether the run passed key at all.
func (r *Record) Passed(key int) bool {
	return r.passed[key]
}
