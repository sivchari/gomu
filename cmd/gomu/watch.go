package main

import (
	"errors"
	"fmt"

	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/pkg/gomu"
	"github.com/spf13/cobra"
)

// newWatchCommand builds the "watch" subcommand.
func newWatchCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "watch [packages]",
		Short: "Test the changed lines each time a file is saved",
		Long: `Watch runs what "gomu run --changed-lines" runs, once at the start and then
each time a Go file, go.mod, go.sum, a file of testdata or an embedded file of
the module is saved, and lists the mutants the tests did not catch.

The lines are counted from where HEAD left the default branch (--base-branch
names another, --base-sha a commit) up to the files on disk, uncommitted and
untracked ones included. Results are shared with "gomu run" and "gomu
survivors", so only what a save can have changed runs again: write a test that
kills a survivor, save it, and it is listed as killed.

A save while mutants run cancels the pass, keeps the verdicts already reached
and starts again. Code that does not compile and tests that do not pass are
said, and watching goes on. Ctrl-C ends it.

  gomu watch
  gomu watch ./pkg/parser/...`,
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		RunE:         runWatch,
	}

	cmd.Flags().String("base-branch", "", "base branch to count changed lines from (default: origin/HEAD, else main, else master)")
	cmd.Flags().String("base-sha", "", "commit to count changed lines from, up to the files on disk")
	cmd.Flags().Int("workers", execution.DefaultWorkers(), "number of parallel workers, at least 1; the default is one per CPU that memory holds at 1 GiB each")
	cmd.Flags().Int("timeout", gomu.DefaultTimeout, "seconds the tests of a package may take without a mutant")
	cmd.Flags().Bool("all-mutants", false, "generate every mutant (see gomu run)")

	return cmd
}

func runWatch(cmd *cobra.Command, args []string) error {
	paths, testArgs := splitPathsAndTestArgs(cmd, args)
	if len(testArgs) > 0 {
		return errors.New("gomu watch takes no flags for go test")
	}

	workers, _ := cmd.Flags().GetInt("workers")
	timeout, _ := cmd.Flags().GetInt("timeout")

	for name, n := range map[string]int{"workers": workers, "timeout": timeout} {
		if n < 1 {
			return fmt.Errorf("invalid --%s %d: it must be at least 1", name, n)
		}
	}

	baseBranch, _ := cmd.Flags().GetString("base-branch")
	baseSHA, _ := cmd.Flags().GetString("base-sha")
	allMutants, _ := cmd.Flags().GetBool("all-mutants")

	err := gomu.Watch(cmd.Context(), cmd.OutOrStdout(), paths, &gomu.RunOptions{
		Workers:    workers,
		Timeout:    timeout,
		BaseBranch: baseBranch,
		BaseSHA:    baseSHA,
		AllMutants: allMutants,
		Progress:   cmd.ErrOrStderr(),
	})
	if err != nil {
		return fmt.Errorf("failed to watch: %w", err)
	}

	return nil
}
