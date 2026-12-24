package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// A value that names no part, and a merge of nothing, are usage errors, which
// end with exit code 2.
func TestShardAndMerge_UsageErrors(t *testing.T) {
	tests := []struct {
		name string
		cmd  func() *cobra.Command
		args []string
		want string
	}{
		{"zeroth", newRunCommand, []string{"--shard", "0/4"}, `invalid --shard: "0/4"`},
		{"past_the_last", newRunCommand, []string{"--shard", "5/4"}, `invalid --shard: "5/4"`},
		{"not_a_part", newRunCommand, []string{"--shard", "x"}, `invalid --shard: "x"`},
		{"empty", newRunCommand, []string{"--shard", ""}, `invalid --shard: ""`},
		{"with_only", newRunCommand, []string{"--shard", "1/2", "--only", "aaaaaaaaaaaa"}, "--shard cannot be combined with --only"},
		{"no_reports_named", newMergeCommand, nil, "requires at least 1 arg"},
		{"no_reports_found", newMergeCommand, []string{"absent"}, "cannot read absent"},
		{"threshold", newMergeCommand, []string{"--threshold", "101", "absent"}, "invalid --threshold"},
		{"output", newMergeCommand, []string{"--output", "xml", "absent"}, "invalid --output"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())

			cmd := tt.cmd()
			// Not nil, which would read the arguments of the test binary.
			cmd.SetArgs(append([]string{}, tt.args...))
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})

			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one with %q", err, tt.want)
			}

			if got := exitCode(err); got != exitFailure {
				t.Errorf("exit code = %d, want %d", got, exitFailure)
			}
		})
	}
}
