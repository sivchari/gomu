package execution

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/testenv"
	"github.com/sivchari/gomu/internal/workspace"
)

// TestProbe_JudgesWritesFromBeforeRunsThatDecidedNothing has the file of a test
// that writes by full path, where there is none, made before the probe starts.
func TestProbe_JudgesWritesFromBeforeRunsThatDecidedNothing(t *testing.T) {
	t.Parallel()

	dir := sourceModule(t)

	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = e.Close() })

	var warnings strings.Builder

	e.SetWarnWriter(&warnings)

	before, err := workspace.Take(filepath.Dir(dir), e.overlay.baseDir)
	if err != nil {
		t.Fatal(err)
	}

	e.keepSource(dir, before)
	write(t, filepath.Join(dir, "out"), "made by the earlier runs", false)

	tests := func(string) mutation.Result {
		if path := filepath.Join(dir, "out"); absent(path) {
			t.Error("the file the earlier runs made is gone")
		}

		return mutation.Result{Status: mutation.StatusSurvived}
	}

	e.probe(context.Background(), dir, 4, func() mutation.Result { return tests(dir) }, tests)

	if s := e.isolationOf(dir); s == nil || s.slots == nil {
		t.Errorf("the tests run at once although a file of the source was made: %q", warnings.String())
	}
}

// TestRunAll_TestsThatWriteOneFileBothWaysRunOneAtATime writes a file both in
// the directory the tests run in and beside its own source file.
func TestRunAll_TestsThatWriteOneFileBothWaysRunOneAtATime(t *testing.T) {
	// With -trimpath, runtime.Caller gives no full path to write by.
	t.Setenv("GOFLAGS", testenv.OriginalGOFLAGS())

	test := `package m

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAdd(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	os.WriteFile("seen", []byte(os.Args[0]), 0o600)
	os.WriteFile(filepath.Join(filepath.Dir(file), "seen"), []byte(os.Args[0]), 0o600)
	if Add(1, 2) != 3 {
		t.Fatal("wrong")
	}
}
`

	_, warnings := runIsolated(t, ModeSchemata, map[string]string{"a.go": survivor, "a_test.go": test})

	if !strings.Contains(warnings, "one process at a time") || !strings.Contains(warnings, "seen") {
		t.Errorf("no note about the file the tests write: %q", warnings)
	}
}
