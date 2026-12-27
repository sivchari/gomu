package analysis

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// readLog writes a test log with the lines and reads it as that of a package in
// the directory p of root.
func readLog(t *testing.T, root, lines string, env, dirs []string) (TestReads, error) {
	t.Helper()

	log := filepath.Join(t.TempDir(), "log")
	write(t, log, "# test log\n"+lines)

	// A run that begins after every file the tests made was written.
	return ReadTestLog(log, root, filepath.Join(root, "p"), time.Now().Add(time.Hour), env, dirs)
}

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadTestLog_NamesWhatWasAskedFor(t *testing.T) {
	root, outside, own := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, filepath.Join(root, "p", "a.txt"), "a")

	reads, err := readLog(t, root, "getenv B\ngetenv A\ngetenv MINE\ngetenv A\nopen a.txt\n"+
		"stat "+filepath.Join(outside, "x")+"\nopen "+filepath.Join(own, "made", "by", "gomu")+"\nopen "+own+"\n"+
		"chdir "+root+"\nopen p/a.txt\nstat q\n", []string{"MINE"}, []string{own})
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"A", "B"}; !slices.Equal(reads.Env, want) {
		t.Errorf("env = %v, want %v", reads.Env, want)
	}

	if want := []string{"p/a.txt"}; !slices.Equal(reads.Opens, want) {
		t.Errorf("opens = %v, want %v", reads.Opens, want)
	}

	// The directory changed to is looked at too.
	want := []string{".", "q", filepath.Join(outside, "x")}
	slices.Sort(want)

	if !slices.Equal(reads.Stats, want) {
		t.Errorf("stats = %v, want %v", reads.Stats, want)
	}
}

// What the tests found in a file written while they ran is not known, whether
// they wrote it or someone else did. A directory they added to is what a later
// run finds there.
func TestReadTestLog_RefusesWhatWasWrittenWhileItRan(t *testing.T) {
	root := t.TempDir()
	given := filepath.Join(root, "p", "given")
	write(t, given, "1")

	before := time.Now().Add(-time.Hour)
	if err := os.Chtimes(given, before, before); err != nil {
		t.Fatal(err)
	}

	since := time.Now()

	write(t, filepath.Join(root, "p", "made"), "1")

	for lines, want := range map[string]bool{
		"open given\nopen .\n": true,
		"open made\n":          false,
		"stat made\n":          false,
	} {
		log := filepath.Join(t.TempDir(), "log")
		write(t, log, "# test log\n"+lines)

		reads, err := ReadTestLog(log, root, filepath.Join(root, "p"), since, nil, nil)
		if got := err == nil; got != want {
			t.Errorf("%q: got %+v, %v, want it read = %v", lines, reads, err, want)
		}
	}
}

func TestReadTestLog_RefusesWhatItCannotTell(t *testing.T) {
	root := t.TempDir()

	large := filepath.Join(root, "p", "large")
	write(t, large, "")

	if err := os.Truncate(large, maxReadFile+1); err != nil {
		t.Fatal(err)
	}

	for name, lines := range map[string]string{
		"a file too large": "open large\n",
		"a cut off log":    "getenv A",
		"an unknown line":  "unlink a\n",
		"a line of a word": "open\n",
	} {
		if reads, err := readLog(t, root, lines, nil, nil); err == nil {
			t.Errorf("%s: got %+v, want an error", name, reads)
		}
	}
}

func TestTestReads_Unchanged(t *testing.T) {
	const lines = "getenv GOMU_READS_TEST\nopen data\nopen dir\nopen missing\nstat sized\nstat there\n"

	tests := []struct {
		name   string
		change func(t *testing.T, p string)
		want   bool
	}{
		{"nothing", func(*testing.T, string) {}, true},
		{"the time of a file", func(t *testing.T, p string) {
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(filepath.Join(p, "data"), old, old); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a variable", func(t *testing.T, _ string) { t.Setenv("GOMU_READS_TEST", "1") }, false},
		{"a variable set to nothing", func(t *testing.T, _ string) { t.Setenv("GOMU_READS_TEST", "") }, false},
		{"GODEBUG", func(t *testing.T, _ string) { t.Setenv("GODEBUG", "gctrace=0") }, false},
		{"the content of a file", func(t *testing.T, p string) { write(t, filepath.Join(p, "data"), "2") }, false},
		{"a file that appears", func(t *testing.T, p string) { write(t, filepath.Join(p, "missing"), "") }, false},
		{"a new name in a directory", func(t *testing.T, p string) { write(t, filepath.Join(p, "dir", "new"), "") }, false},
		{"the content of a file only listed", func(t *testing.T, p string) { write(t, filepath.Join(p, "dir", "old"), "2") }, true},
		{"the size of a file asked about", func(t *testing.T, p string) { write(t, filepath.Join(p, "sized"), "22") }, false},
		{"a file asked about that goes", func(t *testing.T, p string) {
			if err := os.Remove(filepath.Join(p, "there")); err != nil {
				t.Fatal(err)
			}
		}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Set here so that it is restored, and unset for the first reading.
			t.Setenv("GOMU_READS_TEST", "")
			t.Setenv("GODEBUG", "")

			if err := os.Unsetenv("GOMU_READS_TEST"); err != nil {
				t.Fatal(err)
			}

			root := t.TempDir()
			p := filepath.Join(root, "p")

			for _, name := range []string{"data", "dir/old", "sized", "there"} {
				write(t, filepath.Join(p, name), "1")
			}

			reads, err := readLog(t, root, lines, nil, nil)
			if err != nil {
				t.Fatal(err)
			}

			tt.change(t, p)

			if got := reads.Unchanged(root); got != tt.want {
				t.Errorf("unchanged = %v, want %v", got, tt.want)
			}
		})
	}
}

// The same module somewhere else, as CI checks it out, reads the same.
func TestTestReads_UnchangedElsewhere(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()

	for _, root := range []string{first, second} {
		write(t, filepath.Join(root, "p", "data"), "1")
	}

	reads, err := readLog(t, first, "open data\nstat data\nopen "+filepath.Join(first, "p")+"\n", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	if !reads.Unchanged(second) {
		t.Errorf("%+v changed", reads)
	}
}
