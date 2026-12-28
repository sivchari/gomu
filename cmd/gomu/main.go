// Package main provides the CLI interface for gomu mutation testing tool.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/shard"
	"github.com/sivchari/gomu/pkg/gomu"
	"github.com/spf13/cobra"
)

var (
	// Version information set by ldflags.
	version = "dev"
	commit  = "none"
	date    = "unknown"

	verbose bool
)

var rootCmd = &cobra.Command{
	Use:   "gomu",
	Short: "A high-performance mutation testing tool for Go",
	Long: `gomu is a mutation testing tool that helps validate the quality of your Go test suite.
It introduces controlled changes (mutations) to your code and checks if your tests catch them.

Run gomu in a Go module to get started. Use gomu run --help for run options.

Features:
- Results of unchanged packages are reused between runs
- Git integration for change detection  
- Parallel execution with goroutines
- Go-specific mutations (generics, error handling, etc.)`,
	RunE: func(cmd *cobra.Command, args []string) error {
		run := newRunCommand()
		run.SetContext(cmd.Context())
		run.SetOut(cmd.OutOrStdout())
		run.SetErr(cmd.ErrOrStderr())

		paths, testArgs := splitPathsAndTestArgs(cmd, args)

		return runMutationTesting(run, paths, testArgs)
	},
	// Usage is noise once flags have parsed and RunE fails (for example on a
	// quality-gate miss); main prints the error itself, so cobra must not too.
	SilenceUsage:  true,
	SilenceErrors: true,
}

var runCmd = newRunCommand()

// newRunCommand builds the "run" subcommand. It is a constructor, rather than
// a package-level literal, so tests can create isolated instances instead of
// reusing the shared runCmd - cobra/pflag retain parse state such as
// ArgsLenAtDash across repeated Execute calls on the same command.
func newRunCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run [packages] [-- test flags]",
		Short: "Run mutation testing on packages",
		Long: `Run mutation testing on the named packages, or on the whole module.

Packages are written as for the go command: "." or "./pkg" is that one package,
"./..." or "./pkg/..." the packages below as well, and import paths work too.
Several may be named, and so may single .go files. As with "go test ./...",
directories starting with "_" or ".", testdata, vendor and other modules are
left out unless named themselves.

Of those, the files changed since the default branch are mutated, uncommitted
ones included; a changed _test.go file selects its package. If that selects
nothing, or there is nothing to compare with, all of them are. --base-branch or
--base-sha limit the run to the changes, even to none.

--changed-lines narrows the run from the changed files to the changed lines,
counted from the same base. A change of tests alone selects nothing, and nothing
selected is a success.

  gomu run
  gomu run ./pkg/parser ./internal/...

The exit code is 0 when the run succeeded, 1 when the quality gate is not met
(or a mutant of --only was not killed) and 2 when gomu could not tell: it did
not run, or it could not test the mutants.

Flags placed after -- are forwarded to "go test" verbatim (and, for the
flags go build also understands such as -tags or -race, to the compile
check that precedes it):

  gomu run ./pkg -- -short
  gomu run ./pkg -- -run '^TestUnit'
  gomu run ./pkg -- -tags=integration

To check single mutants, for example the ones "gomu survivors" lists, name them:

  gomu run --only a1b2c3d4e5f6,9f8e7d6c5b4a

This runs only those mutants, whatever is stored for them, prints one line each
("a1b2c3d4e5f6 KILLED by TestCount" or "a1b2c3d4e5f6 SURVIVED") and updates only
their results in .gomu/. The exit code is 0 if all of them were killed, 1 if at
least one was not, and 2 if they could not be run (unknown ID, no stored
results, code that changed since, tests that do not pass).

With --ci-mode on a pull request, the comment is posted with the token in
GOMU_GITHUB_TOKEN, else in GITHUB_TOKEN. The tests gomu runs do not get
GOMU_GITHUB_TOKEN, but do get a GITHUB_TOKEN that is set.

To split a run over several machines, give each one part, and combine the
reports with "gomu merge":

  gomu run --shard 1/4    # on the first of four machines, and so on
  gomu merge reports/     # on one machine, with every mutation-report.json

The parts share out the mutants of one run, so they need the same commit, gomu,
flags and Go toolchain. A part writes mutation-report.json whatever --output
says, and leaves the threshold and the pull request comment to "gomu merge".
--shard 1/1 is the same as no flag.

By default each package is built once, with every mutant it can switch at run
time compiled in (--engine=schemata). Mutants that cannot be switched, such as
those in constant expressions, are built one by one. --engine=overlay builds
one program per mutant.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			paths, testArgs := splitPathsAndTestArgs(cmd, args)

			return runMutationTesting(cmd, paths, testArgs)
		},
		// See rootCmd: cobra's usage dump after a RunE error is noise.
		SilenceUsage: true,
	}

	cmd.Flags().BoolP("list", "l", false, "list supported mutators and exit")
	cmd.Flags().Bool("dry-run", false, "show which mutations would run per file, without executing them")
	cmd.Flags().Bool("ci-mode", false, "enable CI mode with quality gates and reporting")
	cmd.Flags().Float64("threshold", 80.0, "minimum mutation score, from 0 to 100; enforced when set, and with --ci-mode also at its default")
	cmd.Flags().String("output", "console", "output format: console, json, html or text")
	cmd.Flags().Bool("fail-on-gate", true, "fail build when quality gate is not met")
	cmd.Flags().Int("workers", execution.DefaultWorkers(), "number of parallel workers, at least 1; the default is one per CPU that memory holds at 1 GiB each")
	cmd.Flags().Int("timeout", gomu.DefaultTimeout, "seconds the tests of a package may take without a mutant; a mutant gets ten times as long as they took (at least 2s), never more than this")
	cmd.Flags().Bool("incremental", true, "only run files changed since the base (see above); false runs all files. Results of mutants whose package inputs are unchanged are reused either way (see --fresh)")
	cmd.Flags().Bool("changed-lines", false, "mutate only the lines added or modified since the base, not whole files (see above)")
	cmd.Flags().String("base-branch", "", "base branch for incremental analysis (default: origin/HEAD, else main, else master)")
	cmd.Flags().String("base-sha", "", "base commit SHA for incremental analysis; when set, the files changed between it and HEAD (commits only, not the working tree) are computed with a tree diff, so no git history is needed")
	cmd.Flags().Bool("include-generated", false, "include files marked with the standard Go generated-code comment as mutation targets")
	cmd.Flags().String("engine", "schemata", "how mutants are built and run: schemata (build each package once, switch mutants at run time) or overlay (build one program per mutant)")
	cmd.Flags().Bool("select-tests", true, "run each mutant first against the tests that run its code, and against every test only where those pass; a mutant no test runs is NOT_COVERED. false runs every test for every mutant")
	cmd.Flags().Bool("fresh", false, "ignore the stored results in .gomu/ and run every mutant and every package's tests; the new results are still stored")
	cmd.Flags().StringSlice("only", nil, "run only the mutants with these IDs (repeatable, or comma-separated), always afresh, and update only their stored results. The IDs are the ones `gomu survivors` prints. Exits 0 if all of them were killed, 1 if one was not, 2 if they could not be run")
	cmd.Flags().String("shard", "", "run the i-th of n parts of the run, written i/n with 1 <= i <= n, to share it between machines; \"gomu merge\" combines the reports (see above)")
	cmd.Flags().Bool("all-mutants", false, "generate every mutant: each replacement of a comparison or of && and ||, not only the minimal set that no test can tell apart from the others (a < b becomes <=, != and false; with this flag also >, >=, == and !=), and the mutants the skip rules leave out")

	return cmd
}

// newSurvivorsCommand builds the "survivors" subcommand.
func newSurvivorsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "survivors [packages]",
		Short: "List the mutants the tests did not catch, from the last run",
		Long: `List the mutants that survived the last run, or that no test runs, with the
change each one makes, so that a test can be written for it. No tests run:
the results come from .gomu/results.json in the module root, which "gomu run"
writes.

  gomu survivors
  gomu survivors ./pkg/parser/...
  gomu survivors --format json

Packages, written as for "gomu run", limit the list. Each mutant is
shown with its ID: check one with "gomu run --only ID". A mutant whose code
changed since it was recorded is marked stale; "gomu run" refreshes it.

The json format is an array of objects with the fields id, status, file,
line, column, function, mutator, original, mutated, before, after, coveredBy,
stale and command.`,
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			format, _ := cmd.Flags().GetString("format")

			return gomu.SurvivorsPatterns(cmd.OutOrStdout(), args, &gomu.SurvivorsOptions{Format: format})
		},
	}

	cmd.Flags().String("format", gomu.FormatText, "output format (text, json)")

	return cmd
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print version information",
	Run: func(_ *cobra.Command, _ []string) {
		fmt.Printf("gomu version %s\n", version)
		fmt.Printf("  commit: %s\n", commit)
		fmt.Printf("  built:  %s\n", date)
	},
}

func init() {
	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "verbose output")

	rootCmd.AddCommand(runCmd)
	rootCmd.AddCommand(newMergeCommand())
	rootCmd.AddCommand(newWatchCommand())
	rootCmd.AddCommand(newSurvivorsCommand())
	rootCmd.AddCommand(versionCmd)
}

// outputFormats are the values --output accepts.
var outputFormats = []string{"console", "json", "html", "text"}

// validateFlags rejects flag values that make no sense, before anything runs.
func validateFlags(cmd *cobra.Command) error {
	for _, name := range []string{"workers", "timeout"} {
		if n, _ := cmd.Flags().GetInt(name); n < 1 {
			return fmt.Errorf("invalid --%s %d: it must be at least 1", name, n)
		}
	}

	return validateVerdictFlags(cmd)
}

// validateVerdictFlags checks the flags that run and merge share.
func validateVerdictFlags(cmd *cobra.Command) error {
	if output, _ := cmd.Flags().GetString("output"); !slices.Contains(outputFormats, output) {
		return fmt.Errorf("invalid --output %q: it must be one of %s", output, strings.Join(outputFormats, ", "))
	}

	// Written this way round so that NaN is rejected too.
	if t, _ := cmd.Flags().GetFloat64("threshold"); !(t >= 0 && t <= 100) {
		return fmt.Errorf("invalid --threshold %v: it must be between 0 and 100", t)
	}

	return nil
}

// splitPathsAndTestArgs separates the package patterns from the go test flags
// forwarded after "--", using cmd.ArgsLenAtDash() to find the split point Cobra
// recorded while parsing.
func splitPathsAndTestArgs(cmd *cobra.Command, args []string) (paths, testArgs []string) {
	dashAt := cmd.ArgsLenAtDash()
	if dashAt < 0 {
		return args, nil
	}

	return args[:dashAt], args[dashAt:]
}

func runMutationTesting(cmd *cobra.Command, paths, testArgs []string) error {
	// --list is informational only: print the supported mutators and exit
	// without discovering files or running any mutation.
	if list, _ := cmd.Flags().GetBool("list"); list {
		warnIgnoredFlags(cmd)

		return listMutators(cmd.OutOrStdout())
	}

	if err := validateFlags(cmd); err != nil {
		return err
	}

	shardIndex, shardCount, err := shardFlag(cmd)
	if err != nil {
		return err
	}

	// Read CLI flags
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	ciMode, _ := cmd.Flags().GetBool("ci-mode")
	workers, _ := cmd.Flags().GetInt("workers")
	timeout, _ := cmd.Flags().GetInt("timeout")
	output, _ := cmd.Flags().GetString("output")
	incremental, _ := cmd.Flags().GetBool("incremental")
	changedLines, _ := cmd.Flags().GetBool("changed-lines")
	baseBranch, _ := cmd.Flags().GetString("base-branch")
	baseSHA, _ := cmd.Flags().GetString("base-sha")
	threshold, _ := cmd.Flags().GetFloat64("threshold")
	failOnGate, _ := cmd.Flags().GetBool("fail-on-gate")
	includeGenerated, _ := cmd.Flags().GetBool("include-generated")
	engineName, _ := cmd.Flags().GetString("engine")
	selectTests, _ := cmd.Flags().GetBool("select-tests")
	fresh, _ := cmd.Flags().GetBool("fresh")
	only, _ := cmd.Flags().GetStringSlice("only")
	allMutants, _ := cmd.Flags().GetBool("all-mutants")

	if verbose {
		fmt.Printf("Running mutation testing with the following settings:\n")
		fmt.Printf("  Packages: %s\n", strings.Join(paths, " "))
		fmt.Printf("  CI Mode: %t\n", ciMode)
		fmt.Printf("  Workers: %d\n", workers)
		fmt.Printf("  Timeout: %d seconds\n", timeout)
		fmt.Printf("  Output: %s\n", output)
		fmt.Printf("  Incremental: %t\n", incremental)

		if baseBranch != "" {
			fmt.Printf("  Base Branch: %s\n", baseBranch)
		}

		fmt.Printf("  Engine: %s\n", engineName)

		if baseSHA != "" {
			fmt.Printf("  Base SHA: %s\n", baseSHA)
		}

		if shardCount > 1 {
			fmt.Printf("  Shard: %d/%d\n", shardIndex, shardCount)
		}

		if ciMode || cmd.Flags().Changed("threshold") {
			fmt.Printf("  Threshold: %.1f%%\n", threshold)
			fmt.Printf("  Fail on Gate: %t\n", failOnGate)
		}

		fmt.Println()
	}

	// Create run options from CLI flags
	opts := &gomu.RunOptions{
		Workers:          workers,
		Timeout:          timeout,
		Output:           output,
		Incremental:      incremental,
		ChangedLines:     changedLines,
		BaseBranch:       baseBranch,
		BaseSHA:          baseSHA,
		Threshold:        threshold,
		ThresholdSet:     cmd.Flags().Changed("threshold"),
		FailOnGate:       failOnGate,
		Verbose:          verbose,
		CIMode:           ciMode,
		DryRun:           dryRun,
		IncludeGenerated: includeGenerated,
		TestArgs:         testArgs,
		Engine:           engineName,
		NoTestSelection:  !selectTests,
		Fresh:            fresh,
		Only:             only,
		AllMutants:       allMutants,
		ShardIndex:       shardIndex,
		ShardCount:       shardCount,
		Progress:         cmd.ErrOrStderr(),
	}

	return runWith(cmd, paths, opts)
}

// shardFlag returns the part that --shard names, or zeros without the flag.
func shardFlag(cmd *cobra.Command) (index, count int, err error) {
	if !cmd.Flags().Changed("shard") {
		return 0, 0, nil
	}

	value, _ := cmd.Flags().GetString("shard")

	index, count, err = shard.Parse(value)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid --shard: %w", err)
	}

	return index, count, nil
}

// runWith runs mutation testing with opts.
func runWith(cmd *cobra.Command, paths []string, opts *gomu.RunOptions) error {
	engine, err := gomu.NewEngine(opts)
	if err != nil {
		return fmt.Errorf("failed to create engine: %w", err)
	}

	if err := engine.RunPatterns(cmd.Context(), paths, opts); err != nil {
		return fmt.Errorf("mutation testing failed: %w", err)
	}

	return nil
}

// Exit codes, the same for every command.
const (
	// exitMutantsRemain: the run completed and its verdict is negative: the
	// quality gate is not met, or a mutant of gomu run --only was not killed.
	exitMutantsRemain = 1
	// exitFailure: there is no verdict to trust: gomu could not run, or it
	// could not test the mutants.
	exitFailure = 2
)

// exitCode returns the exit code for the error of a command.
func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, gomu.ErrMutantsRemain), errors.Is(err, gomu.ErrQualityGate):
		return exitMutantsRemain
	default:
		return exitFailure
	}
}

// warnIgnoredFlags warns on stderr about flags the user explicitly set that
// --list ignores, since --list exits before those flags take effect.
func warnIgnoredFlags(cmd *cobra.Command) {
	ignorable := []string{"dry-run", "ci-mode", "threshold", "output", "fail-on-gate", "workers", "timeout", "incremental", "changed-lines", "base-branch", "base-sha", "include-generated", "engine", "select-tests", "fresh", "only", "shard", "all-mutants"}

	var ignored []string

	for _, name := range ignorable {
		if cmd.Flags().Changed(name) {
			ignored = append(ignored, "--"+name)
		}
	}

	if len(ignored) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: --list ignores %s\n", strings.Join(ignored, ", "))
	}
}

// listMutators writes the catalog of supported mutators, one per line, with
// names and descriptions aligned into columns.
func listMutators(w io.Writer) error {
	mutators := gomu.SupportedMutators()

	fmt.Fprintf(w, "Supported mutators (%d):\n", len(mutators))

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, m := range mutators {
		fmt.Fprintf(tw, "  %s\t%s\n", m.Name, m.Description)
	}

	if err := tw.Flush(); err != nil {
		return fmt.Errorf("failed to write mutator list: %w", err)
	}

	return nil
}

func main() {
	os.Exit(run())
}

// interruptSignals returns the signals that cancel a run. SIGHUP is left
// alone where gomu was started ignoring it, as by nohup: asking to be told of
// it would end that.
func interruptSignals() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}

	return signals
}

// run executes the command line and returns the exit code, so that the
// deferred stop runs before the process exits.
func run() int {
	// An interrupt cancels the run, which kills the test processes it started;
	// they run in process groups of their own, so the terminal's Ctrl-C does
	// not reach them, and neither does its hangup.
	ctx, stop := signal.NotifyContext(context.Background(), interruptSignals()...)
	defer stop()

	go func() {
		<-ctx.Done()
		// Restore the default, so that a second signal ends gomu at once.
		stop()
	}()

	if err := rootCmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)

		return exitCode(err)
	}

	return 0
}
