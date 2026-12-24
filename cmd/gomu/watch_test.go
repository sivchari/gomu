package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestWatchCommand_Flags(t *testing.T) {
	var got []string

	newWatchCommand().Flags().VisitAll(func(f *pflag.Flag) { got = append(got, f.Name) })

	want := []string{"all-mutants", "base-branch", "base-sha", "timeout", "workers"}
	if !slices.Equal(got, want) {
		t.Errorf("flags = %v, want %v", got, want)
	}
}

func TestWatchCommand_Registered(t *testing.T) {
	if !slices.ContainsFunc(rootCmd.Commands(), func(c *cobra.Command) bool { return c.Name() == "watch" }) {
		t.Error("gomu has no watch command")
	}
}

func TestWatchCommand_RejectsArguments(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{name: "test flags", args: []string{".", "--", "-short"}, want: "go test"},
		{name: "no workers", args: []string{"--workers=0"}, want: "--workers"},
		{name: "no timeout", args: []string{"--timeout=0"}, want: "--timeout"},
		{name: "unknown package", args: []string{"./no-such-directory"}, want: "does not exist"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newWatchCommand()
			cmd.SetArgs(tt.args)
			cmd.SilenceErrors = true

			err := cmd.ExecuteContext(t.Context())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("gomu watch %v = %v, want an error with %q", tt.args, err, tt.want)
			}

			if exitCode(err) != exitFailure {
				t.Errorf("exit code = %d, want %d", exitCode(err), exitFailure)
			}
		})
	}
}
