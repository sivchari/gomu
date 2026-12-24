package main

import (
	"fmt"

	"github.com/sivchari/gomu/pkg/gomu"
	"github.com/spf13/cobra"
)

// newMergeCommand builds the "merge" subcommand.
func newMergeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "merge <report.json|directory>...",
		Short: "Combine the reports of the parts of a run split with --shard",
		Long: `Merge combines the reports that "gomu run --shard i/n" wrote and ends the way
one run over all mutants would: it writes the report in the --output format,
enforces the threshold and, with --ci-mode, comments on the pull request. A
directory stands for every mutation-report.json in it and below.

  gomu merge reports/
  gomu merge --ci-mode --threshold 80 part1.json part2.json

Every part of one run must be there exactly once: merge fails when one is
missing or given twice, or when they differ in commit, code, mutants, gomu
version or options. Run it in the module, checked out at the same commit: where
a report has its part's .gomu/results.json beside it, the verdicts are stored
in .gomu/ for the next run to reuse.

The exit code is 0 when the run succeeded, 1 when the quality gate is not met
and 2 when gomu could not tell: a part is missing or does not belong, or a
package could not be tested.`,
		Args:         cobra.MinimumNArgs(1),
		SilenceUsage: true,
		RunE:         runMerge,
	}

	cmd.Flags().Bool("ci-mode", false, "enable CI mode with quality gates and reporting")
	cmd.Flags().Float64("threshold", 80.0, "minimum mutation score, from 0 to 100; enforced when set, and with --ci-mode also at its default")
	cmd.Flags().String("output", "console", "output format: console, json, html or text")
	cmd.Flags().Bool("fail-on-gate", true, "fail build when quality gate is not met")

	return cmd
}

func runMerge(cmd *cobra.Command, args []string) error {
	if err := validateVerdictFlags(cmd); err != nil {
		return err
	}

	ciMode, _ := cmd.Flags().GetBool("ci-mode")
	threshold, _ := cmd.Flags().GetFloat64("threshold")
	output, _ := cmd.Flags().GetString("output")
	failOnGate, _ := cmd.Flags().GetBool("fail-on-gate")

	err := gomu.Merge(cmd.Context(), args, &gomu.MergeOptions{
		Output:       output,
		Threshold:    threshold,
		ThresholdSet: cmd.Flags().Changed("threshold"),
		FailOnGate:   failOnGate,
		CIMode:       ciMode,
		Verbose:      verbose,
	})
	if err != nil {
		return fmt.Errorf("merge failed: %w", err)
	}

	return nil
}
