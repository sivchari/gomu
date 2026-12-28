package execution

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGoCommand_KeepsScratchSpaceUnderTheEngine(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	out, err := e.goCommand(t.Context(), t.TempDir(), []string{"env", "GOTMPDIR"}).Output()
	if err != nil {
		t.Fatalf("go env: %v", err)
	}

	want := filepath.Join(e.overlay.baseDir, "gotmp")
	if got := string(out); got != want+"\n" {
		t.Errorf("GOTMPDIR = %q, want %q", got, want)
	}

	if err := e.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Errorf("%s was not removed", want)
	}
}
