// Package gomu provides the main API for mutation testing.
package gomu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"text/tabwriter"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/ci"
	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/ignore"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/shard"
	"github.com/sivchari/gomu/internal/timing"
)

// Engine is the main mutation testing engine.
type Engine struct {
	analyzer            *analysis.Analyzer
	mutator             *mutation.Engine
	executor            *execution.Engine
	store               *results.Store
	reporter            *report.Generator
	incrementalAnalyzer *analysis.IncrementalAnalyzer
	qualityGate         *ci.QualityGateEvaluator
	ciReporter          *ci.Reporter
	github              *ci.GitHubIntegration
	scope               *analysis.Scope // what the current run mutates
	// nothingSelected is the line that says why a changed-lines run has nothing
	// to test.
	nothingSelected string
	// comparedBase names what the lines of a changed-lines run are counted from.
	comparedBase string
	// onEmbedded, if set, is called with the files the run's packages embed,
	// before the run reads them for any verdict.
	onEmbedded func(files []string)
	// inputs is the list of what the packages are built from that the current
	// run started and has not yet used, or nil.
	inputs *inputList
	// out receives what a run says before its report; nil means os.Stdout.
	out io.Writer

	// afterPackage, if set, is called once the results of a package are stored.
	// Tests use it to interrupt a run between packages.
	afterPackage func(dir string)
	// afterVerdict, if set, is called once a verdict is stored. Tests use it
	// to interrupt a run in the middle of a package.
	afterVerdict func(mutation.Result)

	// progress reports what the current run does; nil reports nothing.
	progress *progress
	// stored counts the verdicts of the current run that are in the store.
	stored int
	// timing records where the time of a run goes, with -v.
	timing *timing.Recorder
	// hasher hashes the packages of the current run; nil until something asks.
	hasher *analysis.InputHasher
}

// RunOptions contains options for running mutation testing.
type RunOptions struct {
	Workers int
	// Timeout is how long, in seconds, the tests of a package may take without
	// a mutant. For a mutant it is only an upper bound: a package's mutants are
	// given ten times as long as its tests take without one, at least 2s.
	Timeout     int
	Output      string
	Incremental bool
	BaseBranch  string // Branch to compare with; empty means the default branch
	BaseSHA     string // Commit to diff against for incremental analysis; takes precedence over BaseBranch
	Threshold   float64
	FailOnGate  bool
	Verbose     bool
	CIMode      bool
	DryRun      bool     // Discover mutants per file without executing any mutation
	TestArgs    []string // Flags forwarded to go test (and, where applicable, go build)

	// Engine selects how mutants are built and run: "schemata" (the default)
	// builds each package once with its mutants switchable at run time, and
	// "overlay" builds one program per mutant.
	Engine string
	// ThresholdSet says that Threshold was chosen by the caller, which enforces
	// it. Without it only CIMode enforces a threshold.
	ThresholdSet bool

	// Verify runs this many of the mutants decided by the schemata engine
	// through the overlay engine as well, and uses the overlay's result where
	// the two disagree.
	Verify int

	// NoTestSelection makes every mutant run against every test of its
	// package. By default a mutant runs only against the tests that run its
	// code, which are found by running each test alone once per package, and
	// a mutant no test runs is reported as NOT_COVERED without being run.
	NoTestSelection bool

	// Fresh makes a run ignore the results of earlier runs: every mutant runs.
	// The new results are still stored.
	Fresh bool

	// Only limits the run to the mutants with these IDs.
	Only []string

	// ShardIndex and ShardCount make the run one part of ShardCount, the
	// ShardIndex-th counted from 1, so that several machines can share it. A
	// part writes mutation-report.json for Merge to combine, and leaves the
	// threshold and the pull request comment to it. Zero, or a ShardCount of 1,
	// is the whole run.
	ShardIndex int
	ShardCount int

	// Progress is where a run says how far it is, which is standard error for
	// the command line. A terminal gets one line that is rewritten, anything
	// else a line now and then. Nil says nothing.
	Progress io.Writer

	// AllMutants makes the relational and logical mutators generate every
	// replacement operator. By default they generate the minimal set: the
	// replacements that no test can tell apart from those are left out (a < b
	// becomes <=, != and false, not also >, >=, == and !=).
	AllMutants bool

	// ChangedLines restricts mutation testing to the mutants of added and
	// modified lines. The lines are counted as the files of an incremental run
	// are: since BaseSHA up to HEAD, or else since HEAD left the base branch up
	// to the files on disk.
	ChangedLines bool

	// IncludeGenerated makes files carrying the standard Go generated-code
	// marker eligible as mutation targets. They are excluded by default.
	IncludeGenerated bool

	// onDisk counts the changed lines up to the files on disk even from BaseSHA,
	// as Watch does.
	onDisk bool
}

const (
	// formatConsole is the Output that reports to the terminal, the default.
	formatConsole = "console"
	// formatJSON is the Output that writes mutation-report.json.
	formatJSON = "json"
	// formatHTML is the Output that writes mutation-report.html.
	formatHTML = "html"
)

// DefaultTimeout is the Timeout, in seconds, of a run that chooses none. It is
// that of "go test", so that a slow package needs no flag.
const DefaultTimeout = 600

// rejectedTestFlags maps a go test flag name (without leading dashes) that
// TestArgs must not contain to the reason it conflicts with gomu's mutation
// overlay execution.
var rejectedTestFlags = map[string]string{
	"overlay": "gomu manages the overlay for mutation testing",
	"c":       "it would compile a test binary instead of running tests",
	"o":       "it would compile a test binary instead of running tests",
	"args":    "it would break gomu's positional package argument",
}

// ValidateTestArgs rejects TestArgs entries that conflict with gomu's
// mutation overlay execution (-overlay, -c, -o, -args, in -flag/--flag/-flag=value
// form). It is called by Engine.Run before any mutation runs, so both CLI and
// library callers get the same actionable error.
func ValidateTestArgs(testArgs []string) error {
	for _, arg := range testArgs {
		name := strings.TrimLeft(arg, "-")
		if name == arg {
			continue // not a flag
		}

		if idx := strings.Index(name, "="); idx >= 0 {
			name = name[:idx]
		}

		if reason, rejected := rejectedTestFlags[name]; rejected {
			return fmt.Errorf("test arg %q is not allowed: %s", arg, reason)
		}
	}

	return nil
}

// ValidateEngineOptions rejects an unknown Engine and a Verify that makes no
// sense, before any mutation runs.
func ValidateEngineOptions(opts *RunOptions) error {
	if opts == nil {
		return nil
	}

	mode, err := execution.ParseMode(opts.Engine)
	if err != nil {
		return fmt.Errorf("invalid engine: %w", err)
	}

	if opts.Verify < 0 {
		return fmt.Errorf("verify must not be negative, got %d", opts.Verify)
	}

	if opts.Verify > 0 && mode != execution.ModeSchemata {
		return fmt.Errorf("verify needs the %q engine, got %q", execution.ModeSchemata, mode)
	}

	return nil
}

// validateRun rejects the options that make no sense, before anything runs.
func validateRun(opts *RunOptions) error {
	if err := ValidateTestArgs(opts.TestArgs); err != nil {
		return err
	}

	if err := ValidateEngineOptions(opts); err != nil {
		return err
	}

	if err := ValidateOnly(opts); err != nil {
		return err
	}

	if err := shard.Check(opts.ShardIndex, opts.ShardCount); err != nil {
		return fmt.Errorf("invalid shard: %w", err)
	}

	switch {
	case opts.sharded() && len(opts.Only) > 0:
		return errors.New("--shard cannot be combined with --only: the IDs already say which mutants run")
	case opts.ChangedLines && len(opts.Only) > 0:
		return errors.New("--changed-lines cannot be combined with --only")
	case opts.ChangedLines && !opts.Incremental:
		return errors.New("--changed-lines cannot be combined with --incremental=false")
	}

	return nil
}

// discover returns the files of the run and, for a changed-lines run, the
// lines of each that are mutated.
func (e *Engine) discover(path string, opts *RunOptions, ignoreParser analysis.IgnoreParser) ([]analysis.FileAnalysisResult, []string, map[string][]analysis.LineRange, error) {
	if opts.ChangedLines {
		return e.discoverChangedLines(path, opts, ignoreParser)
	}

	analysisResults, files, err := e.performIncrementalAnalysis(path, opts, ignoreParser)

	return analysisResults, files, nil, err
}

// ErrMutantsRemain is wrapped by the error of a run of selected mutants when
// at least one of them was not killed.
var ErrMutantsRemain = errors.New("gomu: not all mutants were killed")

// ErrQualityGate is wrapped by the error of a run whose mutation score is below
// the threshold it has to meet.
var ErrQualityGate = errors.New("quality gate failed")

// ErrNothingTested is wrapped by the error of a run that had mutants to test
// and got no verdict on any of them.
var ErrNothingTested = errors.New("gomu: no mutant could be tested")

// ValidateOnly rejects options that make no sense for a run of selected
// mutants, which has neither a dry run nor a quality gate.
func ValidateOnly(opts *RunOptions) error {
	if opts == nil || len(opts.Only) == 0 {
		return nil
	}

	if opts.DryRun {
		return errors.New("--only cannot be combined with --dry-run")
	}

	if opts.CIMode {
		return errors.New("--only cannot be combined with --ci-mode")
	}

	if opts.ThresholdSet {
		return errors.New("--only cannot be combined with --threshold")
	}

	return nil
}

// MutatorInfo describes a single supported mutator for catalog/listing purposes.
type MutatorInfo struct {
	Name        string
	Description string
}

// SupportedMutators returns the catalog of mutators gomu can apply. It does not
// run any mutation and constructs no analyzer, so it is cheap to call for
// listing purposes.
func SupportedMutators() []MutatorInfo {
	mutators := mutation.SupportedMutators()
	infos := make([]MutatorInfo, len(mutators))

	for i, m := range mutators {
		infos[i] = MutatorInfo{Name: m.Name(), Description: m.Description()}
	}

	return infos
}

// NewEngine creates a new mutation testing engine.
//
// It removes GOMU_GITHUB_TOKEN from the environment of the process, as
// importing this package does, so that the tests and mutants an engine runs do
// not get it. Its value is kept for the pull request comment of CI mode.
func NewEngine(opts *RunOptions) (*Engine, error) {
	// For a program that set the variable after it started.
	ci.HideToken()

	// Create analyzer without ignore parser - it will be set later in Run
	analyzer, err := analysis.New(analysis.WithIncludeGenerated(opts != nil && opts.IncludeGenerated))
	if err != nil {
		return nil, fmt.Errorf("failed to create analyzer: %w", err)
	}

	mutator, err := mutation.New()
	if err != nil {
		return nil, fmt.Errorf("failed to create mutator: %w", err)
	}

	executor, err := execution.New()
	if err != nil {
		return nil, fmt.Errorf("failed to create executor: %w", err)
	}

	if opts != nil {
		mutator.SetAllMutants(opts.AllMutants)
		executor.SetTestArgs(opts.TestArgs)

		mode, err := execution.ParseMode(opts.Engine)
		if err != nil {
			return nil, fmt.Errorf("invalid engine: %w", err)
		}

		executor.SetMode(mode)
		executor.SetVerify(opts.Verify)
		executor.SetTestSelection(!opts.NoTestSelection)

		if opts.Verbose {
			executor.SetNoteWriter(os.Stdout)
		}
	}

	outputFormat := formatConsole
	if opts != nil && opts.Output != "" {
		outputFormat = opts.Output
	}

	reporter, err := report.New(outputFormat)
	if err != nil {
		return nil, fmt.Errorf("failed to create reporter: %w", err)
	}

	engine := &Engine{
		analyzer:            analyzer,
		mutator:             mutator,
		executor:            executor,
		reporter:            reporter,
		incrementalAnalyzer: nil,
	}

	// Initialize CI components if CI mode is enabled
	if opts != nil && opts.CIMode {
		engine.initializeCIComponents(opts)
	}

	return engine, nil
}

// initializeCIComponents initializes CI-specific components.
func (e *Engine) initializeCIComponents(opts *RunOptions) {
	// Set intelligent defaults if opts is nil
	threshold := 80.0
	outputFormat := formatConsole

	if opts != nil {
		threshold = opts.Threshold
		if opts.Output != "" {
			outputFormat = opts.Output
		}
	}

	// Initialize quality gate
	e.qualityGate = ci.NewQualityGateEvaluator(
		true, // enabled by default
		threshold,
	)

	// The HTML report of a run lists every mutant, so the CI reporter leaves it
	// alone and writes mutation-report.json, which the action reads, beside it.
	if outputFormat == formatHTML {
		outputFormat = formatJSON
	}

	// Initialize CI reporter
	outputDir := "."
	e.ciReporter = ci.NewReporter(outputDir, outputFormat)

	// Initialize GitHub integration with environment detection
	e.initializeGitHubIntegration(opts)
}

// initializeGitHubIntegration initializes GitHub integration if conditions are met.
func (e *Engine) initializeGitHubIntegration(opts *RunOptions) {
	ciConfig := ci.LoadConfigFromEnv()
	if !ciConfig.IsCIMode() || ciConfig.PRNumber < 0 {
		return
	}

	token := ci.Token()
	repo := os.Getenv("GITHUB_REPOSITORY")

	if token != "" && repo != "" {
		e.github = ci.NewGitHubIntegration(token, repo, ciConfig.PRNumber)
		e.github.SetSource(ci.SourceFromEnv(repo))

		if opts != nil && opts.Verbose {
			log.Printf("Initialized GitHub integration for PR #%d", ciConfig.PRNumber)
		}
	} else if opts != nil && opts.Verbose {
		log.Printf("GitHub integration disabled: missing token or repository")
	}
}

// setDefaultOptions sets default values for options if not provided.
func (e *Engine) setDefaultOptions(opts *RunOptions) *RunOptions {
	if opts == nil {
		return &RunOptions{
			Workers:     execution.DefaultWorkers(),
			Timeout:     DefaultTimeout,
			Output:      formatConsole,
			Incremental: true,
			Threshold:   80.0,
			FailOnGate:  true,
			Verbose:     false,
		}
	}

	return opts
}

// logStartupInfo logs startup information if verbose mode is enabled.
func (e *Engine) logStartupInfo(path string, opts *RunOptions) {
	if opts.Verbose {
		log.Printf("Starting mutation testing on path: %s", path)
		log.Printf("Running with options: workers=%d, timeout=%d, output=%s, incremental=%t",
			opts.Workers, opts.Timeout, opts.Output, opts.Incremental)
	}
}

// performIncrementalAnalysis performs incremental analysis and returns results and files to process.
func (e *Engine) performIncrementalAnalysis(absPath string, opts *RunOptions, ignoreParser analysis.IgnoreParser) ([]analysis.FileAnalysisResult, []string, error) {
	var err error

	dir := scopeDir(absPath)

	e.incrementalAnalyzer, err = analysis.NewIncrementalAnalyzer(dir, opts.Incremental, opts.BaseBranch)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create incremental analyzer: %w", err)
	}

	// Set ignore parser if provided
	if ignoreParser != nil {
		e.incrementalAnalyzer.SetIgnoreParser(ignoreParser)
	}

	e.incrementalAnalyzer.SetIncludeGenerated(opts.IncludeGenerated)
	e.incrementalAnalyzer.SetBaseSHA(opts.BaseSHA)
	e.incrementalAnalyzer.SetScope(e.scope)

	done := e.timing.Start("load")
	buildCtx, err := e.loadBuildContext(dir, opts)

	done()

	if err != nil {
		return nil, nil, err
	}

	e.incrementalAnalyzer.SetBuildContext(buildCtx)

	// Perform incremental analysis
	done = e.timing.Start("analyze")
	analysisResults, err := e.incrementalAnalyzer.AnalyzeFiles()

	done()

	if err != nil {
		return nil, nil, fmt.Errorf("failed to analyze files: %w", err)
	}

	if opts.Verbose {
		e.incrementalAnalyzer.PrintAnalysisReport(analysisResults)
	}

	switch selection := e.incrementalAnalyzer.Selection(); {
	case selection.All:
		// opts is this run's own copy: later messages then do not speak of a
		// comparison that did not happen.
		opts.Incremental = false
	case opts.BaseSHA == "":
		opts.BaseBranch = selection.Base
	}

	if note := e.incrementalAnalyzer.Selection().Note; note != "" {
		fmt.Println(note)
	}

	// Get files that need processing
	files, err := e.incrementalAnalyzer.GetFilesNeedingUpdate()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get files needing update: %w", err)
	}

	if len(files) == 0 && !opts.Incremental && e.scope.OnlyPackages() {
		fmt.Println("No Go files in the named directories; \"./...\" also names the packages below")
	}

	if opts.Verbose {
		log.Printf("Processing %d files", len(files))
	}

	return analysisResults, files, nil
}

// loadBuildContext resolves the build configuration of the packages under
// dir. The same build flags reach discovery, type analysis, the compile check
// and go test, so a file the build excludes is never mutated. The packages are
// type-checked once and reused for mutant generation and for deciding whether
// a mutant compiles.
func (e *Engine) loadBuildContext(dir string, opts *RunOptions) (*analysis.BuildContext, error) {
	buildCtx, err := analysis.LoadBuildContext(dir, buildflags.Discovery(opts.TestArgs), buildflags.GoEnv(opts.comparesWorkingTree()))
	if err != nil {
		return nil, fmt.Errorf("failed to load build configuration: %w", err)
	}

	e.mutator.SetBuildContext(buildCtx)

	if e.executor != nil {
		e.executor.SetBuildContext(buildCtx)
		e.executor.SetProtectGitIndex(opts.comparesWorkingTree())
	}

	return buildCtx, nil
}

// Run executes mutation testing on what the package pattern path names (see
// RunPatterns). An empty path is the whole module.
func (e *Engine) Run(ctx context.Context, path string, opts *RunOptions) error {
	var patterns []string
	if path != "" {
		patterns = []string{path}
	}

	return e.RunPatterns(ctx, patterns, opts)
}

// RunPatterns executes mutation testing on the packages and files that
// patterns name, as analysis.ResolveScope reads them: "." is one package,
// "./..." every package below it, and without patterns the whole module.
// All of them must belong to one module.
func (e *Engine) RunPatterns(ctx context.Context, patterns []string, opts *RunOptions) error {
	// Also where it ends before anything runs. An engine that is used again
	// makes anew what it needs.
	defer func() { _ = e.executor.Close() }()

	// The run adjusts its own copy of the options.
	ownOpts := *e.setDefaultOptions(opts)
	opts = &ownOpts

	if err := validateRun(opts); err != nil {
		return err
	}

	start := time.Now()

	e.logStartupInfo(strings.Join(patterns, " "), opts)

	absPath, err := e.resolveTarget(patterns, opts)
	if err != nil {
		return err
	}

	if len(opts.Only) > 0 {
		return e.runOnly(ctx, absPath, opts)
	}

	ignoreParser, err := e.loadIgnoreFile(absPath, opts)
	if err != nil {
		return err
	}

	root := moduleRoot(absPath)

	e.mutator.SetRoot(root)

	e.timing = nil
	if opts.Verbose && !opts.DryRun {
		e.timing = timing.New()
	}

	e.executor.SetTiming(e.timing)

	if !opts.DryRun {
		e.progress = startProgress(opts.Progress, opts.Verbose)
		defer e.progress.close()

		e.progress.setPhase("loading packages")

		// A live line must not be written into by what the execution warns of.
		if e.progress != nil && e.progress.live {
			e.executor.SetWarnWriter(e.progress.writer(os.Stderr))
		}
	}

	analysisResults, files, ranges, err := e.discover(absPath, opts, ignoreParser)
	if err != nil {
		return err
	}

	// Dry run stops after discovery: report the mutants that would be generated
	// per file without applying any mutation, running tests, or reporting.
	if opts.DryRun {
		return e.dryRun(os.Stdout, root, files, opts, ranges)
	}

	if len(files) == 0 {
		return e.noFiles(ctx, opts, root, len(analysisResults))
	}

	e.openStore(root)

	outcome, runErr := e.processFiles(ctx, files, opts, scopeDir(absPath), root, ranges)

	e.progress.close()

	if err := e.cleanupAndSave(opts); err != nil {
		return err
	}

	if runErr != nil {
		return e.interrupted(ctx, runErr, outcome)
	}

	summary := e.buildSummary(analysisResults, outcome, start)
	summary.PackageFailures = packageFailures(e.executor.Failures(), opts.Timeout)

	if opts.sharded() {
		return e.concludePart(summary, outcome.part, e.executor.Failures(), opts, root)
	}

	if opts.ChangedLines && outcome.mutants == 0 {
		fmt.Println(e.nothingSelected)

		return e.handleCIWorkflow(ctx, summary, opts)
	}

	return e.judge(ctx, summary, outcome, opts, root, start)
}

// judge ends a run over all of its mutants: it writes the report and says
// whether the run passes.
func (e *Engine) judge(ctx context.Context, summary *report.Summary, outcome *outcome, opts *RunOptions, root string, start time.Time) error {
	// Only mutation-report.json and the pull request comment say it, so a run
	// without them does not read its sources again.
	if opts.CIMode || opts.Output == formatJSON {
		describeUndetected(summary.Results)
	}

	if err := e.reporter.Generate(summary); err != nil {
		return fmt.Errorf("failed to generate report: %w", err)
	}

	writePackageFailures(os.Stdout, summary.PackageFailures)

	gateErr := e.handleCIWorkflow(ctx, summary, opts)

	if len(opts.Only) == 0 {
		e.timing.Write(os.Stdout, opts.Workers)
	}

	if !opts.CIMode {
		gateErr = enforceThreshold(os.Stdout, summary, opts)
	}

	nothingErr := checkTested(os.Stdout, summary, outcome)

	if opts.Output == "" || opts.Output == formatConsole {
		wd, _ := os.Getwd()
		writeNextSteps(os.Stdout, summary.Results, nextSteps{
			dir:      wd,
			suffix:   moduleSuffix(root),
			testArgs: opts.TestArgs,
			noStore:  e.store == nil,
		})
	}

	if opts.Verbose {
		log.Printf("Mutation testing completed in %v", time.Since(start))
	}

	// A run that could not test a package fails whatever the gate says.
	if err := packagesError(summary.PackageFailures); err != nil {
		return err
	}

	if nothingErr != nil {
		return nothingErr
	}

	return gateErr
}

// resolveTarget sets the scope of the run to what patterns name and returns the
// directory, or file, the run starts from.
func (e *Engine) resolveTarget(patterns []string, opts *RunOptions) (string, error) {
	scope, err := analysis.ResolveScope(patterns, buildflags.Discovery(opts.TestArgs), os.Environ())
	if err != nil {
		return "", fmt.Errorf("failed to resolve the target: %w", err)
	}

	e.scope = scope

	return scope.Path(), nil
}

// loadIgnoreFile loads the .gomuignore file that applies to absPath, and
// returns a nil parser when there is none.
func (e *Engine) loadIgnoreFile(absPath string, opts *RunOptions) (loaded analysis.IgnoreParser, err error) {
	ignoreFile, err := ignore.FindIgnoreFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("failed to find .gomuignore file: %w", err)
	}

	if ignoreFile == "" {
		return loaded, nil
	}

	parser := ignore.New()
	if err := parser.LoadFromFile(ignoreFile); err != nil {
		return nil, fmt.Errorf("failed to load .gomuignore file: %w", err)
	}

	if opts.Verbose {
		log.Printf("Loaded .gomuignore file from: %s", ignoreFile)
	}

	// Create new analyzer with ignore parser
	analyzer, err := analysis.New(analysis.WithIgnoreParser(parser), analysis.WithIncludeGenerated(opts.IncludeGenerated))
	if err != nil {
		return nil, fmt.Errorf("failed to create analyzer with ignore parser: %w", err)
	}

	e.analyzer = analyzer

	return parser, nil
}

// openStore reads the stored results of the module in root. Without them the run
// goes on, and reuses and stores nothing.
func (e *Engine) openStore(root string) {
	store, err := results.Open(filepath.Join(root, results.Dir, results.FileName))
	if err != nil {
		log.Printf("Warning: results of earlier runs are neither reused nor stored: %v", err)
	}

	e.store = store
}

// stdout is where a run says what it does before its report.
func (e *Engine) stdout() io.Writer {
	if e.out != nil {
		return e.out
	}

	return os.Stdout
}

// interrupted adds to the error of a run that was cut short how many of its
// verdicts are kept.
func (e *Engine) interrupted(ctx context.Context, err error, out *outcome) error {
	if ctx.Err() == nil || out == nil || e.stored == 0 {
		return err
	}

	return fmt.Errorf("%w; %d of %d verdicts are stored, and the next run keeps them", err, e.stored, out.mutants)
}

// fileMutants is the share of a run's mutants that belongs to one file.
type fileMutants struct {
	file    string
	first   int // index of its first mutant in the run
	count   int
	pending atomic.Int64
	killed  atomic.Int64
}

// outcome is what a run produced.
type outcome struct {
	results []mutation.Result
	// mutants is the number of mutants of the run, results included that were
	// taken over from an earlier run.
	mutants int
	files   int
	reused  int
	// unmutated is the number of files whose mutants could not be generated.
	unmutated int
	// leftOut is the number of mutants that the skip rules or //gomu:ignore
	// comments keep out of the run.
	leftOut int
	// part describes the whole run when this one is a part of it.
	part *report.Part
}

// noFiles ends a run that has no file to mutate.
func (e *Engine) noFiles(ctx context.Context, opts *RunOptions, root string, analyzed int) error {
	if opts.sharded() {
		return e.noFilesPart(opts, root, analyzed)
	}

	if opts.ChangedLines {
		fmt.Println(e.nothingSelected)

		return e.handleCIWorkflow(ctx, &report.Summary{}, opts)
	}

	fmt.Println(noFilesMessage(opts))

	return nil
}

// noFilesMessage says why a run has no file to mutate.
func noFilesMessage(opts *RunOptions) string {
	if !opts.Incremental {
		return "No files to mutate"
	}

	base := opts.BaseBranch
	if opts.BaseSHA != "" {
		base = opts.BaseSHA
	}

	return fmt.Sprintf("No files to mutate: no Go files changed since %s (use --incremental=false to run all files)", base)
}

// processFiles generates the mutants of all files, takes over the results of
// the mutants whose package has not changed since they were decided, runs the
// others through one shared queue, and stores each package's results as soon
// as the package is done.
func (e *Engine) processFiles(ctx context.Context, files []string, opts *RunOptions, scope, root string, ranges map[string][]analysis.LineRange) (*outcome, error) {
	totalFiles := len(files)

	// say writes what only -v wants to know of. A run of selected mutants
	// prints only their verdicts.
	say := func(format string, args ...any) {
		if opts.Verbose && len(opts.Only) == 0 {
			fmt.Printf(format, args...)
		}
	}

	only := newOnlyIDs(opts.Only)
	e.stored = 0
	e.hasher = nil

	say("Processing %d file(s)...\n", totalFiles)

	// perFile holds the mutants of each file that are to be decided.
	perFile := make([][]mutation.Mutant, len(files))
	// dirs are the packages whose tests have to pass for the run to count.
	dirs := make(dirSet)

	e.executor.ForgetPackages()

	// Listed while the mutants are generated.
	e.inputs = e.listInputs(opts, scope)
	defer e.awaitInputs()

	unmutated, leftOut := 0, 0
	// current holds, for each file of a run that stores only some of its
	// mutants, every mutant a full run would have.
	current := make(map[string][]mutation.Mutant)

	for i, file := range files {
		e.progress.setPhase(fmt.Sprintf("generating mutants, file %d/%d", i+1, totalFiles))
		say("[%d/%d] %s ", i+1, totalFiles, filepath.Base(file))

		if opts.Verbose {
			log.Printf("Processing file: %s", file)
		}

		done := e.timing.Start("generate")
		generation, all, err := e.generateSelected(file, ranges)

		done()

		if err != nil {
			// A score over part of the changed lines would look complete.
			if ranges != nil {
				return nil, fmt.Errorf("generate mutants for %s: %w", file, err)
			}

			say("(error: %v)\n", err)
			dirs.add(file)

			unmutated++

			e.progress.print(func() { log.Printf("Warning: failed to generate mutants for %s: %v", file, err) })

			continue
		}

		e.progress.print(func() { warnGeneration(generation) })

		if ranges != nil || opts.sharded() {
			current[results.Relative(root, file)] = all
		}

		leftOut += len(generation.Skipped) + len(generation.Ignored)

		generated := only.keep(generation)

		if len(generated) == 0 {
			say("(no mutants)\n")

			if opts.Verbose {
				log.Printf("No mutants generated for file: %s", file)
			}

			continue
		}

		say("(%d mutants)\n", len(generated))

		if opts.Verbose {
			log.Printf("Generated %d mutants for %s", len(generated), file)
		}

		perFile[i] = generated
	}

	if err := only.missing(); err != nil {
		return nil, err
	}

	part := e.takePart(perFile, opts, scope, root, unmutated, leftOut)
	mutants, owner, shares := gather(files, perFile, dirs)

	e.dropOutdated(current, opts)

	if len(mutants) == 0 {
		return &outcome{unmutated: unmutated, leftOut: leftOut, part: part}, e.checkPackages(ctx, dirs.sorted(), opts)
	}

	e.progress.setPhase("comparing with earlier results")

	done := e.timing.Start("plan reuse")
	plan := e.planReuse(mutants, opts, scope, root)

	done()

	// Hashed before any test runs, so that a file edited while the run lasts
	// does not give its hash to an answer about what it was before.
	importers := e.importersOf(opts, scope, root, mutants)

	// Saved before any verdict: it says which mutant set the verdicts that
	// follow are of, should the run not get to save again.
	if e.store != nil && !plan.partial {
		e.saveStore(opts.Verbose)
	}

	e.refreshReused(plan, root, opts.Verbose)

	if plan.reused > 0 && len(opts.Only) == 0 {
		e.progress.print(func() { fmt.Fprintln(e.stdout(), reuseSummary(plan.reused, len(mutants))) })
	}

	e.progress.setPhase("running the tests without any mutation")

	// Nothing that was reused hides tests that do not pass any more: they run
	// unless they passed with just what is there now.
	e.assumePassed(plan, opts, root)

	err := e.checkPackages(ctx, plan.fullyReused(), opts)

	e.recordPassed(plan, root, opts.Verbose)

	if err != nil {
		return &outcome{mutants: len(mutants)}, err
	}

	// A file whose mutants were all taken over from the last run has none
	// pending and nothing left to report once the others run.
	for i, r := range plan.results {
		if !r.Reused {
			owner[i].pending.Add(1)
		} else if r.Status == mutation.StatusKilled {
			owner[i].killed.Add(1)
		}
	}

	for _, share := range shares {
		if share.pending.Load() == 0 && !e.failedOf(share.file) {
			say("%s -> %d/%d killed (reused)\n", filepath.Base(share.file), share.killed.Load(), share.count)
		}
	}

	if len(plan.toRun) > 0 {
		if err := e.run(ctx, plan, owner, opts, root); err != nil {
			return &outcome{mutants: len(mutants)}, err
		}
	}

	// A package none of whose mutants got as far as a test run has had no
	// baseline either.
	err = e.checkPackages(ctx, dirs.sorted(), opts)

	e.recordPassed(plan, root, opts.Verbose)

	if err != nil {
		return &outcome{mutants: len(mutants)}, err
	}

	reused := plan.reused - e.discardVerdicts(plan.results)

	if err := e.judgeByImporters(ctx, plan.results, importers, opts, root); err != nil {
		return &outcome{mutants: len(mutants)}, err
	}

	return &outcome{
		results:   plan.results,
		mutants:   len(mutants),
		files:     len(shares),
		reused:    reused,
		unmutated: unmutated,
		leftOut:   leftOut,
		part:      part,
	}, nil
}

// gather lines up the mutants of the files, adding to dirs the directory of each
// file that has any. owner[i] is the share that mutants[i] belongs to.
func gather(files []string, perFile [][]mutation.Mutant, dirs dirSet) (mutants []mutation.Mutant, owner, shares []*fileMutants) {
	for i, file := range files {
		if len(perFile[i]) == 0 {
			continue
		}

		dirs.add(file)

		share := &fileMutants{file: file, first: len(mutants), count: len(perFile[i])}
		shares = append(shares, share)

		for range perFile[i] {
			owner = append(owner, share)
		}

		mutants = append(mutants, perFile[i]...)
	}

	return mutants, owner, shares
}

// run runs the mutants of plan that were not taken over, and stores a package's
// results as soon as the last of its mutants is decided.
func (e *Engine) run(ctx context.Context, plan *reusePlan, owner []*fileMutants, opts *RunOptions, root string) error {
	toRun := make([]mutation.Mutant, len(plan.toRun))
	for j, i := range plan.toRun {
		toRun[j] = plan.mutants[i]
	}

	e.executor.SetPriorKillers(plan.killers)
	e.executor.SetBaselineOptional(plan.baselineOptional())
	e.executor.SetTracked(plan.tracked())

	e.stored = plan.reused
	e.startCount(plan)

	onResult := func(j int, r mutation.Result) {
		i := plan.toRun[j]
		plan.results[i] = r

		// A file reports once its last mutant has been decided.
		share := owner[i]
		if r.Status == mutation.StatusKilled {
			share.killed.Add(1)
		}

		if share.pending.Add(-1) == 0 && opts.Verbose && len(opts.Only) == 0 && !e.failedOf(share.file) {
			fmt.Printf("%s -> %d/%d killed\n", filepath.Base(share.file), share.killed.Load(), share.count)
		}

		e.progress.decided(r.Status)

		p := plan.pkgOf[i]
		p.pending--

		// A run that was cancelled cuts test runs and compile checks short,
		// and what those say is no verdict.
		if ctx.Err() != nil {
			return
		}

		e.storeVerdict(p, plan, r, root, opts.Verbose)

		if p.pending == 0 {
			e.storePackage(p, plan, root, opts.Verbose)

			if e.afterPackage != nil {
				e.afterPackage(p.dir)
			}
		}
	}

	ran, err := e.executor.RunAll(ctx, toRun, opts.Workers, opts.Timeout, onResult)
	if err != nil {
		return fmt.Errorf("mutation testing was interrupted: %w", err)
	}

	for j, r := range ran {
		plan.results[plan.toRun[j]] = r
	}

	// How the run was executed is of interest only to whoever asks.
	if len(opts.Only) == 0 && opts.Verbose {
		e.progress.close()
		e.reportEngine(opts)
	}

	e.progress.close()

	if len(opts.Only) == 0 && opts.Verify > 0 {
		if stats := e.executor.Stats(); stats.Verified > 0 {
			fmt.Printf("Verified %d mutant(s) against the overlay engine: %d disagreed\n", stats.Verified, stats.Mismatches)
		}
	}

	// --verify may have replaced results once the packages were stored.
	if opts.Verify > 0 {
		for _, p := range plan.packages {
			e.storePackage(p, plan, root, opts.Verbose)
		}
	}

	return nil
}

// startCount starts the progress count of the mutants of plan.
func (e *Engine) startCount(plan *reusePlan) {
	if e.progress == nil {
		return
	}

	survivors := 0

	for _, r := range plan.results {
		if r.Reused && (r.Status == mutation.StatusSurvived || r.Status == mutation.StatusNotCovered) {
			survivors++
		}
	}

	e.progress.detail = func() string {
		stats := e.executor.Stats()

		switch {
		case stats.Phases[execution.PhaseRecord].Processes > 0:
			return "finding which tests run what"
		case stats.Phases[execution.PhaseBaseline].Processes > 0:
			return "running the tests once"
		}

		return "building"
	}

	e.progress.testing(len(plan.mutants), plan.reused, survivors)
}

// moduleRoot returns the module that holds path, or path itself, or its
// directory, when there is none.
func moduleRoot(path string) string {
	if root := analysis.FindModuleRoot(scopeDir(path)); root != "" {
		return root
	}

	return scopeDir(path)
}

// scopeDir returns path, or the directory of path when it is a file.
func scopeDir(path string) string {
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return filepath.Dir(path)
	}

	return path
}

// reportEngine prints how the run was executed.
func (e *Engine) reportEngine(opts *RunOptions) {
	stats := e.executor.Stats()

	mode := opts.Engine
	if mode == "" {
		mode = string(execution.ModeSchemata)
	}

	fmt.Printf("Engine: %s (%d package build(s) for %d mutant(s), %d mutant(s) built on their own)\n",
		mode, stats.Builds, stats.Switched, stats.Overlaid)

	reportFallbacks(os.Stdout, stats.Fallbacks, opts.Verbose)

	if stats.BuildFailures > 0 {
		fmt.Printf("Warning: %d package(s) did not build with their mutants switched in; their mutants ran one by one\n", stats.BuildFailures)
	}

	if stats.Selected > 0 || stats.SelectionFailures > 0 {
		fmt.Printf("Test selection: %d package(s) run only the tests that cover a mutant, %d mutant(s) are not covered by any test",
			stats.Selected, stats.NotCovered)

		if stats.RecordedEach > 0 {
			fmt.Printf(", %d package(s) recorded test by test", stats.RecordedEach)
		}

		if stats.SelectionFailures > 0 {
			fmt.Printf(", %d package(s) run every test for each mutant", stats.SelectionFailures)
		}

		fmt.Println()
	}

	if stats.Unchanged > 0 {
		fmt.Printf("%d mutant(s) survived without a run: their expression never took another value\n", stats.Unchanged)
	}

	for p, s := range stats.Phases {
		if s.Processes > 0 {
			fmt.Printf("  %-8s %5d test process(es), %v in all\n", execution.Phase(p), s.Processes, s.Time.Round(time.Millisecond))
		}
	}
}

// maxReasons is how many reasons the one-line summary of the mutants built on
// their own names.
const maxReasons = 3

// reportFallbacks says how many mutants were built on their own instead of
// being switched at run time, and why. The mutants are listed one by one when
// verbose.
func reportFallbacks(w io.Writer, fallbacks []execution.Fallback, verbose bool) {
	if len(fallbacks) == 0 {
		return
	}

	counts := make(map[string]int)

	var reasons []string

	for _, f := range fallbacks {
		if counts[f.Reason] == 0 {
			reasons = append(reasons, f.Reason)
		}

		counts[f.Reason]++
	}

	sort.SliceStable(reasons, func(i, j int) bool { return counts[reasons[i]] > counts[reasons[j]] })

	parts := make([]string, 0, maxReasons+1)

	for i, reason := range reasons {
		if i == maxReasons {
			rest := 0
			for _, r := range reasons[i:] {
				rest += counts[r]
			}

			parts = append(parts, fmt.Sprintf("%d for %d other reason(s)", rest, len(reasons)-i))

			break
		}

		parts = append(parts, fmt.Sprintf("%d: %s", counts[reason], reason))
	}

	fmt.Fprintf(w, "Built on their own: %d mutant(s) (%s)\n", len(fallbacks), strings.Join(parts, "; "))

	if !verbose {
		return
	}

	wd, _ := os.Getwd()

	for _, f := range fallbacks {
		name := f.Mutant.FilePath
		if rel, err := filepath.Rel(wd, name); wd != "" && err == nil && !strings.HasPrefix(rel, "..") {
			name = rel
		}

		fmt.Fprintf(w, "  %s:%d:%d %s: %s\n", name, f.Mutant.Line, f.Mutant.Column, f.Mutant.Description, f.Reason)
	}
}

// dryRun reports the mutants that would be generated for each file without
// applying any mutation, running any tests, or producing reports.
func (e *Engine) dryRun(w io.Writer, root string, files []string, opts *RunOptions, ranges map[string][]analysis.LineRange) error {
	if len(files) == 0 {
		switch {
		case opts.ChangedLines:
			fmt.Fprintln(w, e.nothingSelected)
		case opts.Incremental:
			base := opts.BaseBranch
			if opts.BaseSHA != "" {
				base = opts.BaseSHA
			}

			fmt.Fprintf(w, "Dry run: no files to analyze (no changes since %s; use --incremental=false to preview all files)\n", base)
		default:
			fmt.Fprintln(w, "Dry run: no files to analyze")
		}

		return nil
	}

	fmt.Fprintf(w, "Dry run: analyzing %d file(s) (no mutations will be executed)\n", len(files))

	// Discovered files are absolute (derived from the resolved target path);
	// display them relative to the working directory.
	wd, wdErr := os.Getwd()
	if wdErr != nil {
		wd = ""
	}

	totalMutants := 0
	filesWithMutants := 0
	skipped, ignored := 0, 0

	perFile := make([][]mutation.Mutant, len(files))
	failures := make([]error, len(files))

	for i, file := range files {
		generation, _, err := e.generateSelected(file, ranges)
		if err != nil {
			if opts.ChangedLines {
				return fmt.Errorf("generate mutants for %s: %w", file, err)
			}

			failures[i] = err

			continue
		}

		warnGeneration(generation)

		skipped += len(generation.Skipped)
		ignored += len(generation.Ignored)
		perFile[i] = generation.Mutants
	}

	// whole is the number of mutants of the run, of which a part lists only its
	// own.
	whole := len(slices.Concat(perFile...))
	if opts.sharded() {
		keepPart(perFile, opts, root)
		fmt.Fprintln(w, partSize(opts, len(slices.Concat(perFile...)), whole))
	}

	for i, file := range files {
		displayPath := analysis.GetRelativePath(wd, file)

		if failures[i] != nil {
			fmt.Fprintf(w, "\n%s (error: %v)\n", displayPath, failures[i])

			continue
		}

		if len(perFile[i]) == 0 {
			continue
		}

		filesWithMutants++
		totalMutants += len(perFile[i])

		if err := writeDryRunFile(w, displayPath, perFile[i], ranges[file]); err != nil {
			return err
		}
	}

	fmt.Fprintf(w, "\nTotal: %d mutant(s) across %d file(s)\n", totalMutants, filesWithMutants)

	if skipped > 0 {
		fmt.Fprintf(w, "Left out: %d mutant(s) that no test is worth writing for; --all-mutants keeps them\n", skipped)
	}

	if ignored > 0 {
		fmt.Fprintf(w, "Ignored: %d mutant(s) by //gomu:ignore\n", ignored)
	}

	if opts.ChangedLines && whole == 0 {
		fmt.Fprintln(w, e.nothingSelected)
	}

	return nil
}

// warnGeneration logs what is wrong with the //gomu:ignore comments of a file.
func warnGeneration(g mutation.Generation) {
	for _, warning := range g.Warnings {
		log.Printf("Warning: %s", warning)
	}
}

// writeDryRunFile renders a file's discovered mutants as an aligned table.
func writeDryRunFile(w io.Writer, file string, mutants []mutation.Mutant, ranges []analysis.LineRange) error {
	fmt.Fprintf(w, "\n%s (%d mutants)\n", file, len(mutants))

	if ranges != nil {
		labels := make([]string, 0, len(ranges))
		for _, r := range ranges {
			labels = append(labels, fmt.Sprintf("%d-%d", r.Start, r.End))
		}

		fmt.Fprintf(w, "  Changed lines: %s\n", strings.Join(labels, ", "))
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, m := range mutants {
		fmt.Fprintf(tw, "  L%d:%d\t", m.Line, m.Column)

		if ranges != nil {
			fmt.Fprintf(tw, "L%d-%d\t", m.SelectionStartLine, m.SelectionEndLine)
		}

		fmt.Fprintf(tw, "%s\t%s\n", m.MutatorLabel(), m.Description)
	}

	if err := tw.Flush(); err != nil {
		return fmt.Errorf("failed to write mutant table: %w", err)
	}

	return nil
}

// cleanupAndSave handles cleanup and saving operations.
func (e *Engine) cleanupAndSave(opts *RunOptions) error {
	if err := e.executor.Close(); err != nil {
		if opts.Verbose {
			log.Printf("Warning: failed to cleanup execution engine: %v", err)
		}
	}

	return nil
}

// buildSummary builds the mutation testing summary.
func (e *Engine) buildSummary(analysisResults []analysis.FileAnalysisResult, out *outcome, start time.Time) *report.Summary {
	return &report.Summary{
		TotalFiles:     len(analysisResults),
		TotalMutants:   out.mutants,
		ReusedMutants:  out.reused,
		Results:        out.results,
		Duration:       time.Since(start),
		ProcessedFiles: out.files,
	}
}

// handleCIWorkflow handles CI-specific processing if CI mode is enabled.
func (e *Engine) handleCIWorkflow(ctx context.Context, summary *report.Summary, opts *RunOptions) error {
	if opts == nil || !opts.CIMode {
		return nil
	}

	e.initializeCIComponents(opts)

	if err := e.processCIWorkflow(ctx, summary, opts); err != nil {
		return fmt.Errorf("CI workflow failed: %w", err)
	}

	return nil
}

// processCIWorkflow handles CI-specific processing after mutation testing.
func (e *Engine) processCIWorkflow(ctx context.Context, summary *report.Summary, opts *RunOptions) error {
	if opts.Verbose {
		log.Println("Processing CI workflow...")
	}

	ciSummary := e.convertToCISummary(summary)

	var qualityResult *ci.QualityGateResult

	if e.qualityGate != nil {
		if opts.ChangedLines && ciSummary.TotalMutants == 0 {
			fmt.Println("Quality Gate: SKIPPED (no mutants selected)")

			return nil
		}

		qualityResult = e.qualityGate.Evaluate(ciSummary)
		printGate(os.Stdout, qualityResult)
	}

	if e.ciReporter != nil {
		if err := e.ciReporter.Generate(ciSummary, e.qualityGate); err != nil {
			return fmt.Errorf("failed to generate CI reports: %w", err)
		}
	}

	if e.github != nil && qualityResult != nil {
		if err := e.github.CreatePRComment(ctx, ciSummary, qualityResult); err != nil {
			fmt.Printf("Warning: Failed to create PR comment: %v\n", err)
		} else {
			fmt.Println("Posted the mutation testing results to the pull request")
		}
	}

	return gateError(qualityResult, opts)
}

// convertToCISummary returns summary with the reports per file, and the counts
// that follow from its results.
func (e *Engine) convertToCISummary(summary *report.Summary) *report.Summary {
	converted := *summary
	converted.Files = report.FileReports(summary.Results)
	converted.TotalMutants = len(summary.Results)
	converted.KilledMutants = 0

	for _, file := range converted.Files {
		converted.KilledMutants += file.KilledMutants
	}

	return &converted
}
