package gomu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRun_InterruptedReturnsErrorWithoutRecordingResults(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), testModuleContent)
	writeFile(t, filepath.Join(dir, "add.go"), "package add\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n")
	writeFile(t, filepath.Join(dir, "add_test.go"), "package add\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n")

	t.Chdir(dir)

	opts := &RunOptions{Workers: 1, Timeout: 30, Output: "console", Incremental: false}

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err = engine.Run(ctx, dir, opts)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want one wrapping context.Canceled", err)
	}

	// An interrupted run must not persist results for mutants it cut short.
	if data, err := os.ReadFile(filepath.Join(dir, ".gomu_history.json")); err == nil {
		if !jsonHasNoFileEntries(data) {
			t.Errorf("history recorded results of an interrupted run: %s", data)
		}
	}
}

func jsonHasNoFileEntries(data []byte) bool {
	return !containsAny(string(data), "add.go")
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if len(sub) > 0 && len(s) >= len(sub) {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}

	return false
}
