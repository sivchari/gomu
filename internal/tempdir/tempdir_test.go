package tempdir

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// holderEnv makes the test binary hold a directory in the one it names, as a
// gomu does, until it is killed.
const holderEnv = "TEMPDIR_TEST_HOLD"

func TestMain(m *testing.M) {
	if parent := os.Getenv(holderEnv); parent != "" {
		d, err := New(parent, "gomu_overlay_1_")
		if err != nil {
			os.Exit(1)
		}

		_, _ = os.Stdout.WriteString(d.Path + "\n")

		// Ends when the test closes the pipe, should it fail to kill this.
		_, _ = os.Stdin.Read(make([]byte, 1))

		os.Exit(0)
	}

	os.Exit(m.Run())
}

func exists(t *testing.T, path string) bool {
	t.Helper()

	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	return err == nil
}

func TestSweep_RemovesTheDirectoryOfAKilledProcessOnly(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	holder := exec.Command(os.Args[0])
	holder.Env = append(os.Environ(), holderEnv+"="+parent)

	stdout, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	stdin, err := holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = stdin.Close() }()

	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}

	path := strings.TrimSpace(line)

	// Its name says pid 1, which lives, and it is old: only its lock counts.
	old := time.Now().Add(-2 * abandoned)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	Sweep(parent)

	if !exists(t, path) {
		t.Fatal("removed the directory of a running process")
	}

	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}

	_ = holder.Wait()

	Sweep(parent)

	if exists(t, path) {
		t.Errorf("%s stayed after its process was killed", path)
	}
}

func TestSweep_WithoutALock(t *testing.T) {
	t.Parallel()

	const none = "999999999" // no system gives a process so high a number

	self := strconv.Itoa(os.Getpid())

	tests := []struct {
		name  string
		old   bool
		empty bool // it has a lock file that says nothing
		gone  bool
	}{
		{name: "gomu_overlay_" + none + "_1", old: true, gone: true},
		{name: "gomu_overlay_" + none + "_2"},
		{name: "gomu_overlay_" + self + "_3", old: true},
		{name: "gomu_overlay_" + none + "_4", old: true, empty: true, gone: true},
		{name: "gomu_overlay_" + none + "_5", empty: true},
		{name: "gomu-diff-6", old: true, gone: true},
		{name: "gomu-t7", old: true, gone: true},
		{name: "gomu-diff-mine", old: true},
		{name: "gomu_overlay_notes", old: true},
		{name: "other-8", old: true},
	}

	parent := t.TempDir()
	past := time.Now().Add(-2 * abandoned)

	for _, tt := range tests {
		path := filepath.Join(parent, tt.name)
		if err := os.MkdirAll(filepath.Join(path, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}

		if tt.empty {
			if err := os.WriteFile(filepath.Join(path, lockName), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		if tt.old {
			if err := os.Chtimes(path, past, past); err != nil {
				t.Fatal(err)
			}
		}
	}

	Sweep(parent)

	for _, tt := range tests {
		if gone := !exists(t, filepath.Join(parent, tt.name)); gone != tt.gone {
			t.Errorf("%s: removed = %v, want %v", tt.name, gone, tt.gone)
		}
	}
}

func TestDir_RemoveTakesReadOnlyDirectories(t *testing.T) {
	t.Parallel()

	d, err := New(t.TempDir(), "gomu-t")
	if err != nil {
		t.Fatal(err)
	}

	kept := filepath.Join(d.Path, "a", "b")
	if err := os.MkdirAll(kept, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(kept, "f"), nil, 0o400); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{kept, filepath.Dir(kept), d.Path} {
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
	}

	if err := d.Remove(); err != nil {
		t.Fatal(err)
	}

	if exists(t, d.Path) {
		t.Errorf("%s stayed", d.Path)
	}
}
