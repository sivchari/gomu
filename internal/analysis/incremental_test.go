package analysis

import (
	"os"
	"path/filepath"
	"testing"
)

const mainBranch = "main"

const testContent = `package main

func test() {
	return
}
`

func TestIncrementalAnalyzer_NewIncrementalAnalyzer(t *testing.T) {
	tempDir := t.TempDir()

	analyzer, err := NewIncrementalAnalyzer(tempDir, false, "")
	if err != nil {
		t.Fatalf("Failed to create incremental analyzer: %v", err)
	}

	if analyzer.workDir != tempDir {
		t.Error("Work directory not set correctly")
	}

	if analyzer.baseBranch != mainBranch {
		t.Errorf("baseBranch = %q, want main by default", analyzer.baseBranch)
	}
}

func TestIncrementalAnalyzer_AnalyzeFiles(t *testing.T) {
	tempDir := t.TempDir()

	files := []string{filepath.Join(tempDir, "test1.go"), filepath.Join(tempDir, "test2.go")}
	for _, f := range files {
		if err := os.WriteFile(f, []byte(testContent), 0o600); err != nil {
			t.Fatalf("Failed to create test file: %v", err)
		}
	}

	if err := os.WriteFile(filepath.Join(tempDir, "go.mod"), []byte("module test\n"), 0o600); err != nil {
		t.Fatalf("Failed to create go.mod: %v", err)
	}

	analyzer, err := NewIncrementalAnalyzer(tempDir, false, "")
	if err != nil {
		t.Fatalf("Failed to create incremental analyzer: %v", err)
	}

	results, err := analyzer.AnalyzeFiles()
	if err != nil {
		t.Fatalf("Failed to analyze files: %v", err)
	}

	found := make(map[string]FileAnalysisResult)
	for _, r := range results {
		found[r.FilePath] = r
	}

	for _, f := range files {
		r, ok := found[f]
		if !ok {
			t.Errorf("%s not found in results", f)

			continue
		}

		if !r.NeedsUpdate || r.Reason != inScopeReason {
			t.Errorf("%s: NeedsUpdate=%v Reason=%q, want a file in scope", f, r.NeedsUpdate, r.Reason)
		}
	}
}

// The files of a run no longer depend on what an earlier run saw: a file whose
// content and tests are unchanged is still in scope, and its results are
// reused per mutant.
func TestIncrementalAnalyzer_GetFilesNeedingUpdate(t *testing.T) {
	tempDir := t.TempDir()
	testFile := filepath.Join(tempDir, "test.go")

	if err := os.WriteFile(testFile, []byte(testContent), 0o600); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	if err := os.WriteFile(filepath.Join(tempDir, "go.mod"), []byte("module test\n"), 0o600); err != nil {
		t.Fatalf("Failed to create go.mod: %v", err)
	}

	analyzer, err := NewIncrementalAnalyzer(tempDir, false, "")
	if err != nil {
		t.Fatalf("Failed to create incremental analyzer: %v", err)
	}

	for range 2 {
		files, err := analyzer.GetFilesNeedingUpdate()
		if err != nil {
			t.Fatalf("Failed to get files needing update: %v", err)
		}

		if len(files) != 1 || files[0] != testFile {
			t.Errorf("files = %v, want [%s]", files, testFile)
		}
	}
}

func TestIncrementalAnalyzer_PrintAnalysisReport(t *testing.T) {
	tempDir := t.TempDir()

	analyzer, err := NewIncrementalAnalyzer(tempDir, false, "")
	if err != nil {
		t.Fatalf("Failed to create incremental analyzer: %v", err)
	}

	// This should not panic
	analyzer.PrintAnalysisReport([]FileAnalysisResult{
		{FilePath: "/test/file1.go", Reason: inScopeReason, NeedsUpdate: true},
		{FilePath: "/test/file2.go", Reason: missingFileReason},
	})
}

func TestIncrementalAnalyzer_EdgeCases(t *testing.T) {
	analyzer, err := NewIncrementalAnalyzer(t.TempDir(), false, "")
	if err != nil {
		t.Fatalf("Failed to create incremental analyzer: %v", err)
	}

	// Should handle empty directory gracefully
	results, err := analyzer.AnalyzeFiles()
	if err != nil {
		t.Fatalf("Failed to analyze empty directory: %v", err)
	}

	if len(results) != 0 {
		t.Errorf("Expected 0 results for empty directory, got %d", len(results))
	}

	files, err := analyzer.GetFilesNeedingUpdate()
	if err != nil {
		t.Fatalf("Failed to get files needing update: %v", err)
	}

	if len(files) != 0 {
		t.Errorf("Expected 0 files needing update for empty directory, got %d", len(files))
	}
}

func TestIncrementalAnalyzer_InvalidPath(t *testing.T) {
	if _, err := NewIncrementalAnalyzer("/nonexistent/path", false, ""); err == nil {
		t.Error("Expected error for non-existent path")
	}
}

func TestIncrementalAnalyzer_analyzeFile(t *testing.T) {
	tmpDir := t.TempDir()

	analyzer, err := NewIncrementalAnalyzer(tmpDir, true, "")
	if err != nil {
		t.Fatalf("Failed to create incremental analyzer: %v", err)
	}

	result := analyzer.analyzeFile("/non/existent/file.go")
	if result.NeedsUpdate || result.Reason != missingFileReason {
		t.Errorf("non-existent file: NeedsUpdate=%v Reason=%q", result.NeedsUpdate, result.Reason)
	}

	testFile := filepath.Join(tmpDir, "test.go")
	if err := os.WriteFile(testFile, []byte(testContent), 0o600); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	result = analyzer.analyzeFile(testFile)
	if !result.NeedsUpdate || result.Reason != inScopeReason {
		t.Errorf("existing file: NeedsUpdate=%v Reason=%q", result.NeedsUpdate, result.Reason)
	}
}

func TestIncrementalAnalyzer_getFilesToAnalyze_BaseSHAWinsOverBaseBranch(t *testing.T) {
	tmpDir := t.TempDir()
	runGit := initUnsignedRepo(t, tmpDir)

	commitFiles(t, tmpDir, runGit, map[string]string{"a.go": "package main\n"})

	baseSHA := headSHA(t, tmpDir)

	commitFiles(t, tmpDir, runGit, map[string]string{"b.go": "package main\n"})
	runGit("checkout", "-b", "feature")
	commitFiles(t, tmpDir, runGit, map[string]string{"c.go": "package main\n"})

	newAnalyzer := func(t *testing.T) *IncrementalAnalyzer {
		t.Helper()

		analyzer, err := NewIncrementalAnalyzer(tmpDir, true, mainBranch)
		if err != nil {
			t.Fatalf("NewIncrementalAnalyzer: %v", err)
		}

		return analyzer
	}

	t.Run("uses the base branch when no SHA is set", func(t *testing.T) {
		files, err := newAnalyzer(t).getFilesToAnalyze()
		if err != nil {
			t.Fatalf("getFilesToAnalyze: %v", err)
		}

		if len(files) != 1 || files[0] != filepath.Join(tmpDir, "c.go") {
			t.Errorf("files = %v, want only c.go", files)
		}
	})

	t.Run("uses the base SHA when set", func(t *testing.T) {
		analyzer := newAnalyzer(t)
		analyzer.SetBaseSHA(baseSHA)

		files, err := analyzer.getFilesToAnalyze()
		if err != nil {
			t.Fatalf("getFilesToAnalyze: %v", err)
		}

		if len(files) != 2 {
			t.Errorf("files = %v, want b.go and c.go", files)
		}
	})

	t.Run("does not fall back to the base branch when the SHA is invalid", func(t *testing.T) {
		analyzer := newAnalyzer(t)
		analyzer.SetBaseSHA("0000000000000000000000000000000000000bad")

		if _, err := analyzer.getFilesToAnalyze(); err == nil {
			t.Error("expected error for an invalid base SHA")
		}
	})
}
