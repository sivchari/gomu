package analysis

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// What TestReads may hold and still be hashed, which bounds what looking at it
// again costs.
const (
	maxReads     = 10_000 // names, and entries of one directory
	maxReadFile  = 64 << 20
	maxReadBytes = 256 << 20
)

// clockSlack is how far the time a file system gives a file may lag behind the
// time the process reads.
const clockSlack = 20 * time.Millisecond

// TestReads is what a run of a package's tests asked the system for and may
// answer otherwise another time: the environment variables and files that "go
// test" looks at again before it says that it has a result already.
//
// What a process the tests start reads is not part of it, nor is anything that
// is neither a file nor in the environment.
type TestReads struct {
	Env []string `json:"env,omitempty"`
	// Stats and Opens are the files of which the tests asked what they are, and
	// what they hold. Those of the module are relative to its root.
	Stats []string `json:"stats,omitempty"`
	Opens []string `json:"opens,omitempty"`
	// Hash is of the values and files as the run left them. Files are hashed by
	// content, not by time, which a new checkout changes.
	Hash string `json:"hash"`
}

// ReadTestLog returns what a test binary that ran in dir, a package of the
// module in root, wrote to log, the file of its -test.testlogfile. The
// variables in env and the files in or below dirs, the caller's own, are left
// out. It fails where the tests read a file written after since, when the run
// began: what they found in it is not known.
func ReadTestLog(log, root, dir string, since time.Time, env, dirs []string) (TestReads, error) {
	var reads TestReads

	data, err := os.ReadFile(log)
	if err != nil {
		return reads, fmt.Errorf("failed to read the test log: %w", err)
	}

	lines, ok := strings.CutPrefix(string(data), "# test log\n")
	if !ok || !bytes.HasSuffix(data, []byte("\n")) {
		return reads, errors.New("the test log is not complete")
	}

	// Pseudo files say something else each time.
	dirs = append([]string{"/dev", "/proc", "/sys"}, dirs...)
	names, stats, opens := map[string]bool{}, map[string]bool{}, map[string]bool{}
	wd := dir

	for line := range strings.SplitSeq(strings.TrimSuffix(lines, "\n"), "\n") {
		if line == "" {
			continue
		}

		op, name, ok := strings.Cut(line, " ")
		if !ok {
			return reads, fmt.Errorf("the test log has the line %q", line)
		}

		if op == "getenv" {
			if !slices.Contains(env, name) {
				names[name] = true
			}

			continue
		}

		if !filepath.IsAbs(name) {
			name = filepath.Join(wd, name)
		}

		set := opens

		switch op {
		case "chdir":
			wd, set = name, stats
		case "stat":
			set = stats
		case "open":
		default:
			return reads, fmt.Errorf("the test log has the line %q", line)
		}

		if slices.ContainsFunc(dirs, func(own string) bool { return within(own, name) }) {
			continue
		}

		if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() && info.ModTime().After(since.Add(-clockSlack)) {
			return reads, fmt.Errorf("%s, which the tests read, was written while they ran", name)
		}

		if within(root, name) {
			rel, _ := filepath.Rel(root, name)
			name = filepath.ToSlash(rel)
		}

		set[name] = true
	}

	reads.Env = slices.Sorted(maps.Keys(names))
	reads.Stats = slices.Sorted(maps.Keys(stats))
	reads.Opens = slices.Sorted(maps.Keys(opens))
	reads.Hash, err = reads.hash(root)

	return reads, err
}

// NoReads returns the TestReads of a package of the module in root whose tests
// asked for nothing, as of one without a test file.
func NoReads(root string) (TestReads, error) {
	var (
		reads TestReads
		err   error
	)

	reads.Hash, err = reads.hash(root)

	return reads, err
}

// Unchanged reports whether what was read is still as it was, in the module in
// root.
func (r TestReads) Unchanged(root string) bool {
	now, err := r.hash(root)

	return err == nil && now == r.Hash
}

// hash hashes what reading r gives now. It fails where that cannot be told for
// all of it.
func (r TestReads) hash(root string) (string, error) {
	if len(r.Env)+len(r.Stats)+len(r.Opens) > maxReads {
		return "", fmt.Errorf("the tests read more than %d things", maxReads)
	}

	sum := sha256.New()

	// The runtime reads GODEBUG without logging it.
	for _, name := range append([]string{"GODEBUG"}, r.Env...) {
		value, ok := os.LookupEnv(name)
		writePart(sum, fmt.Sprintf("env\x00%s\x00%t\x00%s", name, ok, value))
	}

	path := func(name string) string {
		if filepath.IsAbs(name) {
			return name
		}

		return filepath.Join(root, filepath.FromSlash(name))
	}

	for _, name := range r.Stats {
		writePart(sum, "stat\x00"+name)

		// Of the link itself and of what it leads to.
		for _, stat := range []func(string) (fs.FileInfo, error){os.Lstat, os.Stat} {
			info, err := stat(path(name))

			switch {
			case errors.Is(err, fs.ErrNotExist):
				writePart(sum, "absent")
			case err != nil:
				writePart(sum, err.Error())
			case info.Mode().IsRegular():
				writePart(sum, fmt.Sprintf("%s %d", info.Mode(), info.Size()))
			default:
				writePart(sum, info.Mode().String())
			}
		}
	}

	left := int64(maxReadBytes)

	for _, name := range r.Opens {
		writePart(sum, "open\x00"+name)

		if err := hashOpened(sum, path(name), &left); err != nil {
			return "", err
		}
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

// hashOpened writes to sum what there is to read at path: the content of a
// file, taken off left, or the names in a directory.
func hashOpened(sum hash.Hash, path string, left *int64) error {
	info, err := os.Stat(path)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		writePart(sum, "absent")
	case err != nil:
		return fmt.Errorf("failed to look at what the tests read: %w", err)
	case info.IsDir():
		entries, err := os.ReadDir(path)
		if err != nil || len(entries) > maxReads {
			return fmt.Errorf("cannot list %s, which the tests read", path)
		}

		for _, e := range entries {
			writePart(sum, e.Type().String()+" "+e.Name())
		}
	case !info.Mode().IsRegular():
		// Opening a pipe would wait for its writer.
		writePart(sum, info.Mode().String())
	case info.Size() > min(maxReadFile, *left):
		return fmt.Errorf("%s, which the tests read, is too large to hash", path)
	default:
		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read what the tests read: %w", err)
		}

		*left -= int64(len(content))
		writePart(sum, string(content))
	}

	return nil
}

// within reports whether path is dir or below it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
