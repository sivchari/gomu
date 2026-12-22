package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/pkg/gomu"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestListMutators(t *testing.T) {
	var buf bytes.Buffer
	if err := listMutators(&buf); err != nil {
		t.Fatalf("listMutators: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "Supported mutators") {
		t.Errorf("output missing header:\n%s", out)
	}

	mutators := gomu.SupportedMutators()
	if len(mutators) == 0 {
		t.Fatal("no supported mutators reported")
	}

	for _, m := range mutators {
		if !strings.Contains(out, m.Name) {
			t.Errorf("output missing mutator name %q:\n%s", m.Name, out)
		}

		if !strings.Contains(out, m.Description) {
			t.Errorf("output missing description %q:\n%s", m.Description, out)
		}
	}
}

func TestSplitPathsAndTestArgs(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		wantPaths    []string
		wantTestArgs []string
	}{
		{
			name:         "no path no dash",
			args:         []string{"run"},
			wantPaths:    nil,
			wantTestArgs: nil,
		},
		{
			name:         "path no dash",
			args:         []string{"run", "./pkg"},
			wantPaths:    []string{"./pkg"},
			wantTestArgs: nil,
		},
		{
			name:         "dash without path",
			args:         []string{"run", "--", "-short"},
			wantPaths:    nil,
			wantTestArgs: []string{"-short"},
		},
		{
			name:         "path and dash",
			args:         []string{"run", "./pkg", "--", "-short"},
			wantPaths:    []string{"./pkg"},
			wantTestArgs: []string{"-short"},
		},
		{
			name:         "multiple flags after dash preserve boundaries",
			args:         []string{"run", "./pkg", "--", "-short", "-race", "-run", "^TestUnit"},
			wantPaths:    []string{"./pkg"},
			wantTestArgs: []string{"-short", "-race", "-run", "^TestUnit"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{
				Use:  "run",
				Args: cobra.ArbitraryArgs,
				RunE: func(_ *cobra.Command, _ []string) error { return nil },
			}
			cmd.Flags().BoolP("list", "l", false, "")

			cmd.SetArgs(tt.args[1:])

			var gotPaths []string

			var gotTestArgs []string

			cmd.RunE = func(cmd *cobra.Command, args []string) error {
				gotPaths, gotTestArgs = splitPathsAndTestArgs(cmd, args)

				return nil
			}
			if err := cmd.Execute(); err != nil {
				t.Fatalf("Execute: %v", err)
			}

			if !slices.Equal(gotPaths, tt.wantPaths) {
				t.Errorf("paths = %q, want %q", gotPaths, tt.wantPaths)
			}

			if !reflect.DeepEqual(gotTestArgs, tt.wantTestArgs) {
				t.Errorf("testArgs = %v, want %v", gotTestArgs, tt.wantTestArgs)
			}
		})
	}
}

func TestRunArgsValidation(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{
			name:    "no args",
			args:    []string{"run"},
			wantErr: false,
		},
		{
			name:    "one path arg",
			args:    []string{"run", "./pkg"},
			wantErr: false,
		},
		{
			name:    "several patterns are allowed",
			args:    []string{"run", "a", "b"},
			wantErr: false,
		},
		{
			name:    "dash with no path is allowed",
			args:    []string{"run", "--", "-short"},
			wantErr: false,
		},
		{
			name:    "path and dash is allowed",
			args:    []string{"run", "./pkg", "--", "-short"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			// A fresh command per subtest, rather than the shared rootCmd/runCmd,
			// avoids pflag's ArgsLenAtDash staying stale across repeated Execute
			// calls when a later case's args contain no "--" of their own.
			// --list (placed before any "--") short-circuits real execution so
			// a valid-looking case never actually runs mutation testing.
			cmd := newRunCommand()
			cmd.SetArgs(append([]string{"--list"}, tt.args[1:]...))
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)

			err := cmd.Execute()
			if tt.wantErr && err == nil {
				t.Error("expected error but got none")
			}

			if !tt.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestRunRejectsConflictingTestArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer

	cmd := newRunCommand()
	cmd.SetArgs([]string{"--", "-overlay=foo.json"})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected an actionable error rejecting -overlay, got none")
	}

	if !strings.Contains(err.Error(), "-overlay=foo.json") {
		t.Errorf("expected error to name the offending flag, got: %v", err)
	}
}

func TestRunChangedLinesFlags(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{name: "conflict", args: []string{"--changed-lines", "--incremental=false"}, want: "--incremental=false"},
		{name: "only conflict", args: []string{"--changed-lines", "--only", "mutant"}, want: "--only"},
		{name: "working tree requires changed lines", args: []string{"--working-tree"}, want: "--working-tree requires --changed-lines"},
		{name: "working tree requires incremental", args: []string{"--changed-lines", "--working-tree", "--incremental=false"}, want: "--incremental=false"},
		{name: "working tree excludes only", args: []string{"--changed-lines", "--working-tree", "--only", "mutant"}, want: "--only"},
		{name: "requires Git", args: []string{"--changed-lines", "--dry-run"}, want: "Git repository"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())

			cmd := newRunCommand()
			cmd.SetArgs(tt.args)
			cmd.SetOut(new(bytes.Buffer))
			cmd.SetErr(new(bytes.Buffer))

			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestRunListWarnsIgnoredFlags(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantWarning bool
		wantFlag    string
	}{
		{
			name:        "list with changed-lines warns about ignored flag",
			args:        []string{"run", "--list", "--changed-lines"},
			wantWarning: true,
			wantFlag:    "--changed-lines",
		},
		{
			name:        "list alone produces no warning",
			args:        []string{"run", "--list"},
			wantWarning: false,
		},
		{
			name:        "list with output warns about ignored flag",
			args:        []string{"run", "--list", "--output", "json"},
			wantWarning: true,
			wantFlag:    "--output",
		},
		{
			name:        "list with include-generated warns about ignored flag",
			args:        []string{"run", "--list", "--include-generated"},
			wantWarning: true,
			wantFlag:    "--include-generated",
		},
		{
			name:        "list with base-sha warns about ignored flag",
			args:        []string{"run", "--list", "--base-sha", "abc123"},
			wantWarning: true,
			wantFlag:    "--base-sha",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			rootCmd.SetArgs(tt.args)
			rootCmd.SetOut(&stdout)
			rootCmd.SetErr(&stderr)

			if err := rootCmd.Execute(); err != nil {
				t.Fatalf("Execute: %v", err)
			}

			errOut := stderr.String()

			if tt.wantWarning {
				if !strings.Contains(errOut, tt.wantFlag) {
					t.Errorf("expected warning mentioning %s, got: %q", tt.wantFlag, errOut)
				}
			} else if errOut != "" {
				t.Errorf("expected no warning, got: %q", errOut)
			}

			// Reset flags for subsequent test cases since runCmd is a
			// package-level var shared across tests.
			if err := runCmd.Flags().Set("output", "console"); err != nil {
				t.Fatalf("reset output flag: %v", err)
			}

			if err := runCmd.Flags().Set("include-generated", "false"); err != nil {
				t.Fatalf("reset include-generated flag: %v", err)
			}

			if err := runCmd.Flags().Set("base-sha", ""); err != nil {
				t.Fatalf("reset base-sha flag: %v", err)
			}

			runCmd.Flags().Visit(func(f *pflag.Flag) {
				f.Changed = false
			})
		})
	}
}

func TestRunSilencesUsageOnRunEError(t *testing.T) {
	tests := []struct {
		name            string
		cmd             func() *cobra.Command
		args            []string
		mainPrintsError bool
	}{
		{
			name: "run subcommand on its own",
			cmd:  newRunCommand,
			args: []string{"--", "-overlay=foo.json"},
		},
		{
			name: "run subcommand through the root command",
			cmd:  func() *cobra.Command { return rootCmd },
			// --list=false because TestRunListWarnsIgnoredFlags leaves the shared
			// runCmd with list=true, which would short-circuit RunE.
			args:            []string{"run", "--list=false", "--", "-overlay=foo.json"},
			mainPrintsError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			// Un-mark flags set on the shared runCmd so later tests see a clean slate.
			t.Cleanup(func() {
				runCmd.Flags().Visit(func(f *pflag.Flag) {
					f.Changed = false
				})
			})

			cmd := tt.cmd()
			cmd.SetArgs(tt.args)
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)

			err := cmd.Execute()
			if err == nil {
				t.Fatal("expected RunE to return an error, got none")
			}

			out := stdout.String() + stderr.String()

			if strings.Contains(out, "Usage:") {
				t.Errorf("usage printed for a RunE error, not a flag-parse error: %q", out)
			}

			// main prints the returned error itself, so cobra printing it too
			// would show it twice.
			if tt.mainPrintsError && strings.Contains(out, "Error:") {
				t.Errorf("cobra printed the error that main prints: %q", out)
			}
		})
	}
}

func TestRunOnlyFlagIsRepeatableAndCommaSeparated(t *testing.T) {
	cmd := newRunCommand()
	cmd.SetArgs([]string{"--list", "--only", "aaaaaaaaaaaa,bbbbbbbbbbbb", "--only", "cccccccccccc"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	got, err := cmd.Flags().GetStringSlice("only")
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb", "cccccccccccc"}; !reflect.DeepEqual(got, want) {
		t.Errorf("only = %v, want %v", got, want)
	}
}

func TestExitCode(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"success", nil, 0},
		{"mutants remain", fmt.Errorf("mutation testing failed: %w", gomu.ErrMutantsRemain), exitMutantsRemain},
		{"quality gate not met", fmt.Errorf("mutation testing failed: %w", gomu.ErrQualityGate), exitMutantsRemain},
		{"any other error", errors.New("unknown mutant ID"), exitFailure},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := exitCode(tt.err); got != tt.want {
				t.Errorf("exitCode(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}

	if exitMutantsRemain == exitFailure {
		t.Error("a script cannot tell survivors from a failure when both have one exit code")
	}
}

func TestRunOnlyWrapsFailuresToRunThem(t *testing.T) {
	t.Chdir(t.TempDir())

	cmd := newRunCommand()
	cmd.SetArgs([]string{"--only", "aaaaaaaaaaaa"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("want an error: there are no results to take the ID from")
	}

	if got := exitCode(err); got != exitFailure {
		t.Errorf("exitCode = %d for %v, want %d", got, err, exitFailure)
	}
}

func TestSurvivorsCommand_PrintsToItsOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/m\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(root, ".gomu"), 0o750); err != nil {
		t.Fatal(err)
	}

	store := fmt.Sprintf(`{"version": %d, "entries": [{"id": "aaaaaaaaaaaa", "file": "gone.go", "line": 4, "function": "F", "mutator": "arithmetic", "original": "+", "mutated": "-", "status": "SURVIVED", "inputHash": "h"}]}`, results.Version)
	if err := os.WriteFile(filepath.Join(root, ".gomu", "results.json"), []byte(store), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Chdir(root)

	var stdout bytes.Buffer

	cmd := newSurvivorsCommand()
	cmd.SetArgs([]string{"--format", "json"})
	cmd.SetOut(&stdout)
	cmd.SetErr(&bytes.Buffer{})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	for _, want := range []string{`"id": "aaaaaaaaaaaa"`, `"stale": true`, `"command": "gomu run"`} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %s:\n%s", want, stdout.String())
		}
	}
}

func TestSurvivorsCommand_Errors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no results", nil, "gomu run"},
		{"unknown format", []string{"--format", "yaml"}, "yaml"},
		{"missing path", []string{"./nope"}, "does not exist"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/m\n\ngo 1.22\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			t.Chdir(dir)

			cmd := newSurvivorsCommand()
			cmd.SetArgs(tt.args)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})

			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one that contains %q", err, tt.want)
			}
		})
	}
}

func TestSurvivorsIsARegisteredCommand(t *testing.T) {
	found, _, err := rootCmd.Find([]string{"survivors"})
	if err != nil || found.Name() != "survivors" {
		t.Errorf("rootCmd.Find(survivors) = %v, %v", found, err)
	}
}
