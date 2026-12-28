//go:build unix

package execution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

// shortTempDir sets TMPDIR to a new directory that is short enough for gomu to
// make the directories of test processes in it, which t.TempDir is not.
func shortTempDir(t *testing.T) string {
	t.Helper()

	// In TMPDIR where that is short, so that a run of gomu on gomu removes it
	// too.
	parent := os.TempDir()
	if len(parent) > maxTestTemp/2 {
		parent = "/tmp"
	}

	dir, err := os.MkdirTemp(parent, "t")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("TMPDIR", dir)

	return dir
}

// entries returns the names of what dir holds.
func entries(t *testing.T, dir string) []string {
	t.Helper()

	found, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, len(found))
	for i, e := range found {
		names[i] = e.Name()
	}

	return names
}

// TestRunAll_LeavesNoTemporaryFiles runs mutants whose test process ends
// without the cleanup of t.TempDir.
func TestRunAll_LeavesNoTemporaryFiles(t *testing.T) {
	bc, mutants := module(t, map[string]string{
		"go.mod": "module p\n\ngo 1.22\n",
		"add.go": "package p\n\nfunc Add(a, b int) int { return a + b }\n",
		"add_test.go": `package p

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	t.TempDir()

	if Add(5, 3) != 8 {
		os.Exit(3)
	}
}
`,
	}, "add.go")

	tmp := shortTempDir(t)

	// One engine for both, which has to work after it was closed.
	e := engineFor(t, bc, ModeSchemata)

	for _, mode := range []Mode{ModeSchemata, ModeOverlay} {
		e.SetMode(mode)

		results, err := e.RunAll(t.Context(), mutants, 2, 60, nil)
		if err != nil {
			t.Fatal(err)
		}

		for _, r := range results {
			if r.Status != mutation.StatusKilled {
				t.Errorf("%s: %s is %s (%s), want KILLED", mode, r.Mutant.Description, r.Status, r.Error)
			}
		}

		if err := e.Close(); err != nil {
			t.Fatal(err)
		}

		if left := entries(t, tmp); len(left) != 0 {
			t.Errorf("%s left %v", mode, left)
		}
	}
}

func TestRunTestBinary_TemporaryDirectory(t *testing.T) {
	tmp := shortTempDir(t)
	temp := &testTemp{}
	// Each leaves a read-only directory, and ends in a way that skips its own
	// cleanup.
	bin := script(t, `echo "$TMPDIR"
mkdir -p "$TMPDIR/dir/sub" && chmod 500 "$TMPDIR/dir"
kill -KILL $$`)

	dirs := make([]string, 0, 2)

	for range 2 {
		got := runTestBinary(context.Background(), binaryRun{bin: bin, dir: t.TempDir(), temp: temp}).result()

		dir := strings.TrimSpace(got.Output)
		if !strings.HasPrefix(dir, tmp+string(filepath.Separator)+"gomu-t") {
			t.Fatalf("TMPDIR = %q, want one of gomu's in %s", dir, tmp)
		}

		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("%s stayed after its process", dir)
		}

		dirs = append(dirs, dir)
	}

	if dirs[0] == dirs[1] {
		t.Errorf("two processes had %s", dirs[0])
	}

	// The group of what is made in /tmp of macOS would be that of /tmp.
	info, err := os.Stat(filepath.Dir(dirs[0]))
	if err != nil {
		t.Fatal(err)
	}

	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int(stat.Gid) != os.Getegid() {
		t.Errorf("the group of %s is not %d: %v", filepath.Dir(dirs[0]), os.Getegid(), info.Sys())
	}

	if err := temp.remove(); err != nil {
		t.Fatal(err)
	}

	// The rest of tmp is what this test made with t.TempDir.
	if left, err := filepath.Glob(filepath.Join(tmp, "gomu*")); err != nil || len(left) != 0 {
		t.Errorf("left %v (%v)", left, err)
	}
}

// TestRunTestBinary_LongTemporaryDirectory checks that a test keeps the
// temporary directory of the user where one inside it would be too long for
// the path of a socket.
func TestRunTestBinary_LongTemporaryDirectory(t *testing.T) {
	long := filepath.Join(shortTempDir(t), strings.Repeat("x", maxTestTemp))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TMPDIR", long)

	temp := &testTemp{}
	got := runTestBinary(context.Background(), binaryRun{bin: script(t, `echo "$TMPDIR"`), dir: t.TempDir(), temp: temp}).result()

	if dir := strings.TrimSpace(got.Output); dir != long {
		t.Errorf("TMPDIR = %q, want the user's %q", dir, long)
	}

	if err := temp.remove(); err != nil {
		t.Fatal(err)
	}

	if left, err := filepath.Glob(filepath.Join(long, "gomu*")); err != nil || len(left) != 0 {
		t.Errorf("left %v (%v)", left, err)
	}
}

func TestTestTempParent(t *testing.T) {
	for tmpdir, want := range map[string]string{
		"/var/folders/1d/9t0nkcys781dpt3kx1zkpbjm0000gn/T/":     "/tmp",
		"/var/folders/1d/9t0nkcys781dpt3kx1zkpbjm0000gn/T":      "/tmp",
		"/var/folders/1d/9t0nkcys781dpt3kx1zkpbjm0000gn/T/mine": "/var/folders/1d/9t0nkcys781dpt3kx1zkpbjm0000gn/T/mine",
		"/scratch": "/scratch",
	} {
		t.Setenv("TMPDIR", tmpdir)

		if got := testTempParent(); got != want {
			t.Errorf("testTempParent() with TMPDIR %s = %s, want %s", tmpdir, got, want)
		}
	}
}

func TestNew_RemovesWhatAGomuThatIsGoneLeft(t *testing.T) {
	tmp := shortTempDir(t)

	// No system gives a process so high a number.
	left := filepath.Join(tmp, "gomu_overlay_999999999_1")
	if err := os.Mkdir(left, 0o700); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(left, old, old); err != nil {
		t.Fatal(err)
	}

	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	if err := e.Close(); err != nil {
		t.Fatal(err)
	}

	if names := entries(t, tmp); len(names) != 0 {
		t.Errorf("left %v", names)
	}
}
