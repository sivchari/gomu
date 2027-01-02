package gomu

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/execution"
)

const testModuleContent = `module test

go 1.21
`

func TestNewEngine(t *testing.T) {
	tests := []struct {
		name        string
		opts        *RunOptions
		expectError bool
		errContains string
	}{
		{
			name:        "creates engine successfully with nil options",
			opts:        nil,
			expectError: false,
		},
		{
			name: "creates engine with a threshold",
			opts: &RunOptions{
				ThresholdSet: true,
				Threshold:    90.0,
				Output:       "xml",
				FailOnGate:   true,
			},
			expectError: false,
		},
		{
			name:        "creates engine with empty options",
			opts:        &RunOptions{},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())

			engine, err := NewEngine(tt.opts)

			if tt.expectError {
				if err == nil {
					t.Error("expected error but got none")
				} else if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("expected error to contain %q, got %v", tt.errContains, err)
				}

				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if engine == nil {
				t.Fatal("engine should not be nil")
			}

			// Verify components are initialized
			for _, c := range []struct {
				name string
				got  any
			}{
				{"analyzer", engine.analyzer},
				{"mutator", engine.mutator},
				{"executor", engine.executor},
				{"reporter", engine.reporter},
			} {
				if c.got == nil {
					t.Errorf("%s should not be nil", c.name)
				}
			}
		})
	}
}

func TestRun(t *testing.T) {
	tests := []struct {
		name         string
		setupFunc    func(t *testing.T) (string, func())
		opts         *RunOptions
		expectError  bool
		errContains  string
		setupContext func() context.Context
	}{
		{
			name: "successful run with no files to process",
			setupFunc: func(t *testing.T) (string, func()) {
				tempDir := t.TempDir()
				// Create empty Go module
				writeFile(t, filepath.Join(tempDir, "go.mod"), testModuleContent)

				return tempDir, func() {}
			},
			opts: &RunOptions{
				Workers:     2,
				Timeout:     10,
				Output:      "json",
				Incremental: true,
				Threshold:   80.0,
				FailOnGate:  false,
				Verbose:     true,
			},
			expectError: false,
		},
		{
			name: "successful run with files to process",
			setupFunc: func(t *testing.T) (string, func()) {
				tempDir := t.TempDir()

				// Create go.mod
				writeFile(t, filepath.Join(tempDir, "go.mod"), testModuleContent)

				// Create a simple Go file
				content := `package main

func Add(a, b int) int {
	return a + b
}

func Subtract(a, b int) int {
	return a - b
}
`
				writeFile(t, filepath.Join(tempDir, "math.go"), content)

				// Create test file
				testContent := `package main

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Error("Add failed")
	}
}
`
				writeFile(t, filepath.Join(tempDir, "math_test.go"), testContent)

				return tempDir, func() {}
			},
			opts: &RunOptions{
				Workers:     1,
				Timeout:     60,
				Output:      "json",
				Incremental: false,
				Verbose:     false,
			},
			expectError: false,
		},
		{
			name: "run with nil options uses defaults",
			setupFunc: func(t *testing.T) (string, func()) {
				tempDir := t.TempDir()
				writeFile(t, filepath.Join(tempDir, "go.mod"), testModuleContent)

				return tempDir, func() {}
			},
			opts:        nil,
			expectError: false,
		},
		{
			name: "run with CI mode enabled",
			setupFunc: func(t *testing.T) (string, func()) {
				tempDir := t.TempDir()
				writeFile(t, filepath.Join(tempDir, "go.mod"), testModuleContent)

				// Create a file with mutations
				content := `package main

func IsPositive(n int) bool {
	if n > 0 {
		return true
	}
	return false
}
`
				writeFile(t, filepath.Join(tempDir, "check.go"), content)

				return tempDir, func() {}
			},
			opts: &RunOptions{
				Workers:      1,
				Timeout:      60,
				Output:       "json",
				ThresholdSet: true,
				Threshold:    90.0,
				FailOnGate:   false,
				Verbose:      true,
			},
			expectError: false,
		},
		{
			name: "invalid path returns error",
			setupFunc: func(_ *testing.T) (string, func()) {
				return "/nonexistent/invalid/path", func() {}
			},
			opts: &RunOptions{
				Workers: 1,
				Timeout: 5,
			},
			expectError: true,
			errContains: "does not exist",
		},
		{
			name: "context cancellation",
			setupFunc: func(t *testing.T) (string, func()) {
				tempDir := t.TempDir()
				writeFile(t, filepath.Join(tempDir, "go.mod"), testModuleContent)

				return tempDir, func() {}
			},
			opts: &RunOptions{
				Workers: 1,
			},
			setupContext: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel() // Cancel immediately

				return ctx
			},
			expectError: false, // Should handle cancelled context gracefully
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())

			path, cleanup := tt.setupFunc(t)
			defer cleanup()

			engine, err := NewEngine(tt.opts)
			if err != nil {
				t.Fatalf("failed to create engine: %v", err)
			}

			ctx := context.Background()
			if tt.setupContext != nil {
				ctx = tt.setupContext()
			}

			err = engine.Run(ctx, path, tt.opts)

			if tt.expectError {
				if err == nil {
					t.Error("expected error but got none")
				} else if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("expected error to contain %q, got %v", tt.errContains, err)
				}
			} else {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			}

			// Cleanup
			if engine.executor != nil {
				engine.executor.Close()
			}
		})
	}
}

func TestSetDefaultOptions(t *testing.T) {
	tests := []struct {
		name            string
		input           *RunOptions
		expectWorkers   int
		expectTimeout   int
		expectOutput    string
		expectThreshold float64
	}{
		{
			name:          "nil options returns defaults",
			input:         nil,
			expectWorkers: execution.DefaultWorkers(),
			expectTimeout: DefaultTimeout,
			expectOutput:  "console",
		},
		{
			name: "non-nil options returns as is",
			input: &RunOptions{
				Workers:   2,
				Timeout:   10,
				Output:    "html",
				Threshold: 90.0,
			},
			expectWorkers:   2,
			expectTimeout:   10,
			expectOutput:    "html",
			expectThreshold: 90.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := &Engine{}
			result := engine.setDefaultOptions(tt.input)

			if result.Workers != tt.expectWorkers {
				t.Errorf("expected workers %d, got %d", tt.expectWorkers, result.Workers)
			}

			if result.Timeout != tt.expectTimeout {
				t.Errorf("expected timeout %d, got %d", tt.expectTimeout, result.Timeout)
			}

			if result.Output != tt.expectOutput {
				t.Errorf("expected output %s, got %s", tt.expectOutput, result.Output)
			}

			if result.Threshold != tt.expectThreshold {
				t.Errorf("expected threshold %.1f, got %.1f", tt.expectThreshold, result.Threshold)
			}
		})
	}
}

func TestLogStartupInfo(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		opts      *RunOptions
		expectLog bool
	}{
		{
			name: "verbose mode logs info",
			path: "/test/path",
			opts: &RunOptions{
				Verbose:     true,
				Workers:     2,
				Timeout:     10,
				Output:      "json",
				Incremental: true,
			},
			expectLog: true,
		},
		{
			name: "non-verbose mode doesn't log",
			path: "/test/path",
			opts: &RunOptions{
				Verbose: false,
			},
			expectLog: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(_ *testing.T) {
			engine := &Engine{}
			// Just verify the function doesn't panic
			engine.logStartupInfo(tt.path, tt.opts)
		})
	}
}
