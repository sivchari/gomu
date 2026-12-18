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
// and returns the result of each mutant, by description and line.
func runEngine(t *testing.T, engineName string, verify int) map[string]mutation.Result {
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

	data, err := os.ReadFile(".gomu_history.json")
	if err != nil {
		t.Fatal(err)
	}

	var history struct {
		Entries map[string]struct {
			Results []mutation.Result `json:"results"`
		} `json:"entries"`
	}

	if err := json.Unmarshal(data, &history); err != nil {
		t.Fatal(err)
	}

	byDescription := make(map[string]mutation.Result)

	for _, entry := range history.Entries {
		for _, r := range entry.Results {
			key := fmt.Sprintf("%s %s %s:%d:%d", r.Mutant.Type, r.Mutant.Description, filepath.Base(r.Mutant.FilePath), r.Mutant.Line, r.Mutant.Column)
			byDescription[key] = r
		}
	}

	return byDescription
}

// TestRun_EnginesProduceTheSameResults runs a project with each engine, and
// with --verify, and compares what is recorded for every mutant.
func TestRun_EnginesProduceTheSameResults(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	overlay := runEngine(t, "overlay", 0)
	schemata := runEngine(t, "schemata", 0)
	verified := runEngine(t, "schemata", 3)

	if len(overlay) == 0 {
		t.Fatal("no mutant was recorded")
	}

	switched := 0

	for key, want := range overlay {
		for name, got := range map[string]map[string]mutation.Result{"schemata": schemata, "schemata with verify": verified} {
			r, ok := got[key]
			if !ok {
				t.Errorf("%s: %q is missing", name, key)

				continue
			}

			if r.Status != want.Status {
				t.Errorf("%s: %q is %s, the overlay says %s", name, key, r.Status, want.Status)
			}
		}

		if schemata[key].Engine == "schemata" {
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
