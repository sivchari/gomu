package gomu

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

func TestValidateEngineOptions(t *testing.T) {
	tests := []struct {
		name    string
		opts    *RunOptions
		wantErr string
	}{
		{name: "nil options", opts: nil},
		{name: "default engine", opts: &RunOptions{}},
		{name: "schemata", opts: &RunOptions{Engine: "schemata", Verify: 5}},
		{name: "overlay", opts: &RunOptions{Engine: "overlay"}},
		{name: "unknown engine", opts: &RunOptions{Engine: "turbo"}, wantErr: "unknown engine"},
		{name: "negative verify", opts: &RunOptions{Verify: -1}, wantErr: "must not be negative"},
		{name: "verify needs schemata", opts: &RunOptions{Engine: "overlay", Verify: 2}, wantErr: "verify needs"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateEngineOptions(tt.opts)

			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("error = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestNewEngine_RejectsUnknownEngine(t *testing.T) {
	if _, err := NewEngine(&RunOptions{Engine: "turbo"}); err == nil {
		t.Error("NewEngine must reject an unknown engine")
	}
}

func TestRun_RejectsBadEngineOptions(t *testing.T) {
	engine, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}

	defer engine.executor.Close()

	err = engine.Run(context.Background(), t.TempDir(), &RunOptions{Engine: "overlay", Verify: 1})
	if err == nil || !strings.Contains(err.Error(), "verify needs") {
		t.Errorf("Run error = %v, want a verify complaint", err)
	}
}

// runEngine runs mutation testing on a small project with the given engine
// and returns the engine and the result of each mutant, by description and line.
func runEngine(t *testing.T, engineName string, verify int) (*Engine, map[string]mutation.Result) {
	t.Helper()

	project := t.TempDir()
	writeFile(t, filepath.Join(project, "go.mod"), testModuleContent)
	writeFile(t, filepath.Join(project, "math.go"), `package main

func Add(a, b int) int {
	return a + b
}

func Clamp(x, hi int) int {
	if x > hi {
		return hi
	}

	return x
}
`)
	writeFile(t, filepath.Join(project, "math_test.go"), `package main

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Error("Add failed")
	}
}

func TestClamp(t *testing.T) {
	if Clamp(9, 5) != 5 {
		t.Error("Clamp failed")
	}
}
`)

	t.Chdir(t.TempDir())

	opts := &RunOptions{Workers: 4, Timeout: 60, Output: "json", Engine: engineName, Verify: verify}

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}

	if err := engine.Run(context.Background(), project, opts); err != nil {
		t.Fatalf("Run(%s): %v", engineName, err)
	}

	data, err := os.ReadFile("mutation-report.json")
	if err != nil {
		t.Fatal(err)
	}

	var summary struct {
		Results []mutation.Result `json:"results"`
	}

	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}

	byDescription := make(map[string]mutation.Result)

	for _, r := range summary.Results {
		key := fmt.Sprintf("%s %s %s:%d:%d", r.Mutant.Type, r.Mutant.Description, filepath.Base(r.Mutant.FilePath), r.Mutant.Line, r.Mutant.Column)
		byDescription[key] = r
	}

	return engine, byDescription
}

// TestRun_EnginesProduceTheSameResults runs a project with each engine, the
// schemata one with --verify, and compares what is recorded for every mutant.
// Without a mismatch --verify replaces no result, so those compared are the
// schemata engine's own.
func TestRun_EnginesProduceTheSameResults(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	_, overlay := runEngine(t, "overlay", 0)
	verified, schemata := runEngine(t, "schemata", 3)

	if len(overlay) == 0 {
		t.Fatal("no mutant was recorded")
	}

	if stats := verified.executor.Stats(); stats.Verified != 3 || stats.Mismatches != 0 {
		t.Errorf("--verify=3 verified %d mutants with %d mismatches, want 3 and none", stats.Verified, stats.Mismatches)
	}

	switched := 0

	for key, want := range overlay {
		r, ok := schemata[key]
		if !ok {
			t.Errorf("schemata: %q is missing", key)

			continue
		}

		if r.Status != want.Status {
			t.Errorf("schemata: %q is %s, the overlay says %s", key, r.Status, want.Status)
		}

		if r.Engine == "schemata" {
			switched++
		}

		if want.Engine != "" && want.Engine != "overlay" && want.Status != mutation.StatusNotViable {
			t.Errorf("overlay run: %q ran through %q", key, want.Engine)
		}
	}

	if switched == 0 {
		t.Error("the schemata engine switched nothing")
	}
}
