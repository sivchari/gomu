# gomu

A high-performance mutation testing tool for Go that helps validate the quality of your test suite.

[![Go Version](https://img.shields.io/badge/go-1.21+-blue.svg)](https://golang.org/dl/)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

## What is Mutation Testing?

Mutation testing evaluates the quality of your test suite by introducing controlled changes (mutations) to your code and checking if your tests catch them. If a test fails when code is mutated, the mutation is "killed" (good). If tests still pass, the mutation "survived" (indicates weak tests).

## Features

### High Performance
- **Incremental Analysis**: Only test changed files with Git integration
- **Parallel Execution**: Leverage goroutines for concurrent mutation testing
- **Efficient AST Processing**: Fast Go code analysis and mutation generation

### Go-Specific Optimizations
- **Type-Safe Mutations**: Leverage Go's type system for intelligent mutations
- **Error Handling Patterns**: Specialized mutations for Go error handling
- **Interface Mutations**: Targeted interface implementation testing

### CI/CD Integration
- **Quality Gates**: Configurable mutation score thresholds
- **GitHub Integration**: Automatic PR comments with test results
- **Multiple Output Formats**: JSON, HTML, and console reporting
- **Artifact Generation**: CI-friendly report artifacts

### Developer Experience
- **CLI-Based Configuration**: Simple command-line flags for all settings
- **Rich Reporting**: Detailed HTML, JSON, and console output formats
- **Flexible Targeting**: Run on specific files, directories, or changed files only
- **.gomuignore Support**: Exclude files and directories from mutation testing

### Advanced Analysis
- **Result Reuse**: verdicts are kept in `.gomu/results.json` and reused while the functions the tests ran for them are unchanged
- **Built for Coding Agents**: `gomu survivors` prints each uncaught mutant as an instruction, `gomu run --only` checks one
- **Git Integration**: Automatic detection of changed files
- **Mutation Score**: Comprehensive quality metrics
- **Detailed Reports**: Line-by-line mutation analysis

## Installation

```bash
go install github.com/sivchari/gomu/cmd/gomu@latest
```

Or clone and build:

```bash
git clone https://github.com/sivchari/gomu.git
cd gomu
go build -o gomu ./cmd/gomu
```

## Quick Start

1. **Run on the whole module:**
```bash
gomu run
```

2. **Run in CI environment:**
```bash
gomu run --ci-mode
```

3. **Run on specific packages:**
```bash
gomu run ./pkg/mypackage ./internal/...
```

4. **Verbose output:**
```bash
gomu run -v
```

5. **Custom threshold and workers:**
```bash
gomu run --threshold 85.0 --workers 8
```

## Commands

### Basic Usage

- `gomu run [packages]` - Run mutation testing on packages (default: the whole module)
- `gomu watch [packages]` - Test the changed lines each time a file is saved (see [Watching while you write](#watching-while-you-write))
- `gomu survivors [packages]` - List the mutants the last run did not catch, with the change each makes (see [Working with a coding agent](#working-with-a-coding-agent))
- `gomu version` - Show version information

### While it runs, and afterwards

Progress goes to standard error: on a terminal one line that is rewritten (phase, mutants
done, survivors so far, elapsed time and, once it can be estimated, the time left), elsewhere
a line every 30 seconds. It uses no color and no escape codes.

```
gomu: testing 120/412 (29%), 7 survivors, 1m12s, about 3m left
```

The report starts with the score, lists a few of the places the tests did not catch and the
command to go on with. `-v` adds the per-file results, how the mutants were built and run, and a table of where the time went: each step, when
it ran, and how long the workers were idle.

### Choosing packages

Packages are written as for the go command, and several may be given:

| Argument | What it names |
|----------|---------------|
| (none) | the whole module that holds the current directory |
| `.`, `./pkg` | that one package |
| `./...`, `./pkg/...` | that package and every package below it |
| `example.com/m/pkg` | an import path of the module |
| `pkg/file.go` | one file |

As with `go test ./...`, directories starting with `_` or `.`, `testdata`, `vendor` and other
modules inside the tree are left out. Naming one of them, or something inside it, includes it:
`gomu run ./_examples/...`. All packages of one run must belong to the same module.

### What a run mutates

`gomu run` mutates the Go files you changed since the default branch, uncommitted and untracked
ones included (with `--base-sha`, which is meant for CI, only committed ones); changing a `_test.go`
file selects its whole package. If that selects nothing, or
there is nothing to compare with (no Git, no default branch, a shallow clone without it), it
mutates everything and says so; results of unchanged code are reused, so that costs little
after the first time. When you name the base with `--base-branch` or `--base-sha`, only the
changes count, and a base that cannot be used is an error.

### Run Command Options

| Flag | Default | Description |
|------|---------|-------------|
| `--ci-mode` | `false` | Enable CI mode with quality gates and GitHub integration |
| `--threshold` | `80.0` | Minimum mutation score, 0-100. Enforced when the flag is given; the default of 80 is enforced only with `--ci-mode` |
| `--workers` | one per CPU | Number of parallel workers; the default is no more than the memory of the machine holds at 1 GiB each |
| `--timeout` | `600` | Seconds the tests of a package may take without a mutant; pass more if they need longer. For a mutant it is only an upper bound: a package's mutants are given ten times as long as its tests take on the original code (at least 2s), so a mutant that hangs does not wait for it |
| `--engine` | `schemata` | How mutants are built and run: `schemata` (build each package once, switch mutants on at run time) or `overlay` (build one program per mutant with `go test -overlay`) |
| `--select-tests` | `true` | Run each mutant only against the tests that run its code (see below). `false` runs every test for every mutant |
| `--all-mutants` | `false` | Generate every mutant: each replacement of a comparison and of `&&` / `||` (see Conditional and Logical Mutations), and those the skip rules leave out (see Mutants That Are Not Generated) |
| `--verify` | `0` | Run this many randomly chosen mutants decided by the `schemata` engine through the `overlay` engine as well; where the two disagree a warning is printed and the overlay result is used |
| `--incremental` | `true` | Only run what changed since the base (see [What a run mutates](#what-a-run-mutates)); `false` runs all files. Which files are in the run is all it decides: results are reused either way (see `--fresh`) |
| `--changed-lines` | `false` | Mutate only the lines added or modified since the base, not whole files (see [Mutation testing of changed lines](#mutation-testing-of-changed-lines)) |
| `--base-branch` | the default branch | Base branch for incremental analysis. Without it: what `origin/HEAD` names, else `main`, else `master` |
| `--base-sha` | | Base commit SHA for incremental analysis. Changed files are the ones committed between it and `HEAD`, computed with a tree diff, so no git history is needed; takes precedence over `--base-branch` |
| `--fresh` | `false` | Ignore the results stored in `.gomu/` and run every mutant and every package's tests. The new results are still stored |
| `--shard` | | Run one part of the mutants, written `i/n` (see [Splitting a run over machines](#splitting-a-run-over-machines)) |
| `--only` | | Run only the mutants with these IDs (repeatable or comma-separated), always afresh, and update only their stored results (see [Exit codes](#exit-codes)) |
| `--output` | `console` | Output format (console, json, html, text) |
| `--fail-on-gate` | `true` | Exit 1 when the quality gate is not met; `false` only reports it |
| `--include-generated` | `false` | Include files marked with the standard Go generated-code comment (`// Code generated ... DO NOT EDIT.`) as mutation targets |
| `-v, --verbose` | `false` | Verbose output |

### Exit codes

| Exit code | `gomu run` | `gomu run --only` |
|-----------|------------|-------------------|
| 0 | the run succeeded and every threshold that applies is met | every given mutant was killed |
| 1 | the quality gate is not met (unless `--fail-on-gate=false`) | at least one was `SURVIVED`, `NOT_COVERED`, `TIMED_OUT` or `NOT_VIABLE` |
| 2 | there is no result to trust: the tests of a package do not pass without any mutation, invalid flags, an unknown package pattern, a `--base-branch` or `--base-sha` that cannot be used, the run failed or was interrupted | they could not be run: an unknown ID, no stored results, code that changed since the mutant was recorded, or an `ERROR` |

`gomu survivors` exits 0, or 2 if it could not list them.

`gomu merge` exits like `gomu run` would over all the mutants, and 2 if a part is missing or the reports do not belong
together. A part of a split run (`--shard`) does not judge the threshold, so it exits 0 or 2.

A run that tested nothing has no mutation score: the reports say `nothing was tested` (`mutationScore` is `null` in
JSON). It exits 2 if mutants ended in an error or a file could not be mutated, and 0 if there was nothing to test, such
as a change to type declarations only, or code whose mutants are all [left out](#mutants-that-are-not-generated) or
[ignored](#ignoring-mutants).

### Examples

```bash
# Basic run with default settings
gomu run

# Run with custom threshold
gomu run --threshold 85.0

# Run in CI mode with HTML output
gomu run --ci-mode --output html

# Run with more workers and longer timeout
gomu run --workers 8 --timeout 1200

# Run on specific package with verbose output
gomu run ./internal/mypackage -v

# Disable incremental analysis (run all files)
gomu run --incremental=false

# Rerun every mutant, ignoring the results of earlier runs
gomu run --fresh
```

### Mutation testing of changed lines

`--changed-lines` narrows a run from the changed files to the changed lines, so
that a small change is not held responsible for survivors elsewhere in the file:

```bash
gomu run --changed-lines                      # what you changed since the default branch
gomu run ./pkg/... --changed-lines --dry-run  # which mutants that selects
gomu run --changed-lines --base-sha "$BASE_SHA" --ci-mode --threshold 85  # in CI
```

The lines are counted from the same base as the files of any other run (see
[What a run mutates](#what-a-run-mutates)):

- Without `--base-sha` the files on disk are compared with the commit where
  `HEAD` left the base branch (`--base-branch`, else the default branch), so
  committed, staged, unstaged and untracked changes all count.
- With `--base-sha` only the commits between it and `HEAD` count. A changed file
  must then have no uncommitted edits, or its lines would not be those of the
  commit.

A mutant is selected when the lines of the code it is generated from overlap an
added or modified line. This is deliberately generous: changing the body of an
`if` can select the mutants of its condition, and a changed comment inside a
block can select the removal of the block. `--dry-run` shows the changed lines
and the lines of each selected mutant. A new or renamed file is selected as a
whole; a deletion selects nothing.

A change to a `_test.go` file alone selects nothing: which mutants it decides
differently is only known by running them. Run without `--changed-lines`, which
mutates the whole package of a changed test, to check that.

When nothing is selected, gomu says so in one line and succeeds; unlike a run
without the flag it does not fall back to mutating everything, and no quality
gate is applied.

The IDs of the selected mutants are those of a full run. Their verdicts are
stored next to the others and taken over by later runs, full or not.
`--changed-lines` cannot be combined with `--only` or `--incremental=false`.

### Watching while you write

Leave `gomu watch` running while you work. It tests the lines you changed, as
`gomu run --changed-lines` does, once at the start and again each time you save:

```
$ gomu watch
gomu: watching /home/me/calc, Ctrl-C stops
14:03:05  4 mutants on lines changed since main: 1 killed, 3 survived (1.7s)
  survived     calc.go:4  the condition `a > b` is forced to `true`
  survived     calc.go:4  `a > b` became `a >= b`
  survived     calc.go:4  `a > b` became `a != b`
14:03:41  4 mutants on lines changed since main: 3 killed, 1 survived (1.1s)
  survived     calc.go:4  `a > b` became `a >= b`
  now killed   calc.go:4  the condition `a > b` is forced to `true`
  now killed   calc.go:4  `a > b` became `a != b`
```

- The lines are counted from where `HEAD` left the default branch (`--base-branch` names another
  branch, `--base-sha` a commit) up to the files on disk, uncommitted and untracked ones included.
  Unlike `gomu run`, `--base-sha` includes what is not committed.
- A save is a change of the content of a Go file (tests included), `go.mod`, `go.sum`, `go.work`,
  a file of a `testdata` directory or an embedded file. Several in quick succession become one pass.
- Verdicts are shared with `gomu run` and `gomu survivors`, so only what a save can have changed
  runs again. A test you add is enough for a survivor to be tried again, although the change of a
  test alone selects nothing in `gomu run --changed-lines`.
- A save while mutants run cancels the pass, keeps the verdicts already reached and starts again.
  A new file and a change under `testdata` wait for the pass to end instead, since tests may write
  such files while they run.
- `[new]` marks a survivor that the last pass did not have; `now killed` one that it had.
- Code that does not compile and tests that do not pass are said, and watching goes on.
- No quality gate and no report file, and your files are not touched. Between passes the results are
  not locked, so `gomu run` and `gomu survivors` work in another terminal. Ctrl-C exits 0.

The flags are `--base-branch`, `--base-sha`, `--workers`, `--timeout` and `--all-mutants`, as for
`gomu run`. Flags for `go test` (after `--`) are not taken.

### Forwarding flags to go test

Flags placed after `--` are forwarded to `go test` verbatim, and the subset of them that
`go build` also understands (such as `-tags` or `-race`) are forwarded to the package load
and the compile check that precede it, so the build stays consistent across the whole run:

```bash
# Run only tests not guarded by testing.Short()
gomu run ./pkg -- -short

# Run only tests matching a pattern
gomu run ./pkg -- -run '^TestUnit'

# Build and test with a tag
gomu run ./pkg -- -tags=integration
```

Mutant discovery follows the same build configuration: files that `-tags`, `-race`, `GOOS`,
`GOARCH` or a `_windows.go`-style filename exclude from the build are not mutated and do not
count toward the score. Flags that only select tests, such as `-run`, do not change which
production files are mutated.

The following flags conflict with gomu's mutation overlay execution and are rejected before
any mutation runs: `-overlay` (gomu manages the overlay), `-c` and `-o` (would compile instead
of running tests), and `-args` (would break gomu's positional package argument). `-exec` is
allowed.

gomu's own time limit (see `--timeout`) still applies on top of any `-timeout`
forwarded after `--`. Unless you forward a `-timeout`, a test binary gets none: gomu kills it at
its limit, and the timer of a test timeout would keep the Go runtime from noticing a deadlock. A
package whose tests may ask for `t.Deadline` (they, or the packages of the module they import,
name a `Deadline` method where a `*testing.T` could reach it, or they use `testscript` or
`scripttest`) still gets one.

With the default `schemata` engine the forwarded test flags are handed to the compiled test binary
as `-test.*` flags (`-run X` becomes `-test.run=X`, `-shuffle on` a fixed seed). A flag that a test
binary cannot take, such as `-json` or `-exec`, makes the whole run use the `overlay` engine instead.
`-failfast` is always on: the first failing test is all it takes to kill a mutant.

## .gomuignore

Create a `.gomuignore` file in your project root to exclude files and directories from mutation testing. The syntax is similar to `.gitignore`:

```
# Exclude directories
cmd/
vendor/
testdata/

# Exclude specific files
*_generated.go

# Negate pattern (include previously excluded)
!cmd/important/
```

## How Mutants Are Built and Checked

- **One build per package (`--engine=schemata`, the default).** Compiling and linking a program for every mutant
  costs about a second each, most of it not the tests. Instead, gomu rewrites a package so that each place a mutant
  applies reads a switch, builds the test binary once (`go test -c`), and runs that binary directly for every mutant with
  `GOMU_ACTIVE=<nonce>:<id>` set. The switch lives in a package that exists only in the build's overlay,
  `<module>/internal/gomurt`, which is initialized before any variable of the mutated package. The source is edited by
  inserting text, not by printing the syntax tree again, so line numbers do not move. Operands are evaluated exactly once
  and in order; `&&` and `||` stay short-circuit. Every mutator is switched at run time where it can be: operators and
  conditions, removed statements and blocks (a removed statement runs only while its mutant is off, a removed function or
  loop body is left by a `return` or `continue`, a removed case body by a `break`), and replaced literals and results
  (`string_literal`, `boundary_value`, `return`). What stays built one mutant at a time as before: constant expressions
  and literals that have to be constant (constant and array declarations, case values, struct tags, array indexes), the
  init and post statement of `for`, the init of `if` and `switch`, the body of a `switch` or `select` as a whole,
  operands whose type cannot be written or inferred, and code that calls `recover`. A rewritten site that does not
  type-check is dropped back to that path, and so is a package whose rewritten form does not build. The mutants built
  on their own are written by replacing only the code they change, so their line numbers do not move either.
- **A mutant runs only against the tests that reach it (`--select-tests`, the default).** With the `schemata` engine
  the test binary of a package is first run once with all its tests and `GOMU_RECORD=<nonce>:<file>` set (a `Test`
  function, an `Example` with an output comment, a `Fuzz` target's seed corpus; benchmarks do not run). The runtime
  writes down, as it goes, which switched sites were passed, how often, and which test they were passed on behalf of,
  which it reads from the stack. A site passed from outside any test (an `init` function, `TestMain`, a goroutine no
  test is waiting for, a process a test started), or very often (4096 times), counts as reached by every test. If a
  site is passed from a subtest that a helper function writes, the stack does not say which test it belongs to, and the
  package's tests are recorded one by one instead (`-v` says so). A mutant is run, in one process, against only the tests
  that passed its site, in their usual order and stopping at the first failure; that test killed it (`killedBy` in
  the JSON report; `coveredBy` lists the tests that reach it). A mutant no test reaches is not run and is reported
  `NOT_COVERED`. It counts in the score as a survivor does, because code the tests do not run is code they do not
  check, so the score is what it was without selection; the reports only show the two apart. A run that passes the
  site of its mutant a hundred times as often as the whole suite did (and at least a million times) ends by itself and
  is `TIMED_OUT`, so a mutant that loops does not wait for the timeout, and the time limit of a mutant follows from
  how long the selected tests take without one (ten times that, at least 2s). The mutants whose selected tests take
  longest run first, so that the run does not end waiting for one of them. A test that kills a mutant is run once alone with no mutant on; if it fails, it
  needed another test, and the mutant is run against every test instead. Where the selected tests take very different
  times, the quick ones run first in processes of their own, so that a mutant they catch does not wait for a slow one;
  their failure counts only if they pass there without the mutant, and when they pass, all the selected tests still run
  together as above. So `killedBy` may name a quicker test than the first one in the usual order. A mutant that only
  the leftover state of a
  test that does not reach it exposes (a global one test sets and another reads) survives with selection and is killed
  without it; `--verify` reports such mutants as disagreements. A `-run`, `-skip`, `-fuzz`, `-bench` or `-list` test
  flag leaves the choice of tests to you, and then every test runs for each mutant.
- **Not at all, where the change never shows.** A test can only catch a mutant if the changed expression gives another
  value than the original at least once: `<` turned into `<=` only matters when both sides are equal. The run that
  records all tests together also notes which mutants ever differed, in any test, goroutine, child process, `init` or
  `TestMain`. A mutant that never did is reported `SURVIVED` without a run, since the tests would do the same with it
  on (`coveredBy` still lists the tests that reach it, and `-v` says how many mutants this decided). One that differed
  anywhere, if only in one test, runs against every test that reaches it: a test that sees another value and still
  passes may leave behind what a later test fails on. Values are compared for comparisons, `&&` and `||`, arithmetic
  and bit operators, `!` and `-`, literals, conditions and returned errors. Operands that call functions, receive from
  channels or read maps are never run a second time, and in a package that imports `unsafe` or `C` neither is anything
  else the program would skip; where the answer would need that, the mutant counts as different. A panic counts as a
  difference. Nothing is compared with `-race` or `-shuffle`, given on the command line or in `GOFLAGS`. Comparing adds
  function literals to the code, which renames your own (`pkg.F.func1` may become `pkg.F.func3`), so a package whose
  tests fail on such a build and pass on the original is built once more without it. This rests on one recording: a
  value that depends on time or chance may differ in a later run although it did not in that one. A mutant an earlier
  run saw killed therefore runs anyway, `--verify` checks such verdicts against a build of the mutant on its own, and
  `--select-tests=false` runs every test.
- **Then the packages that import it.** A mutant that survived its own package's tests, or that none of them runs, is run
  against the tests of every other package of the module whose test binary links the mutated one, directly or not,
  whichever packages the run was pointed at. The first one that catches it names itself in `killedIn` (and `coveredBy`
  writes its tests as `import/path.TestName`); one that only runs the code turns `NOT_COVERED` into `SURVIVED`. A
  package whose tests do not pass without any mutation takes no part, and gomu says so; that does not change the exit
  code. What each of them answered is [reused](#reusing-results) while its package and everything that package is built
  from are unchanged, the mutated package included: a run with nothing changed starts no test for it, and after a change
  to one importer's tests only that one is asked again.
- **A baseline comes first.** Before the mutants of a package are run, its tests are run once with no mutant (the test
  binary with `GOMU_ACTIVE` unset, or plain `go test` for mutants built on their own, and with `--engine=overlay`).
  If they fail, do not build or run over the time limit, every mutant of the package is reported `ERROR`: nothing is
  counted as killed by a failure that was there before. gomu names the package, says why and shows the first lines of the
  output, still tests the other packages, and exits 2 whatever the score and the threshold. If the tests pass on the
  original code but not with the mutants switched in, the package's mutants are built one by one instead. A package
  whose results are all reused is checked with a plain `go test`, so reused results never hide tests that stopped
  passing, unless its tests already passed with just what is there now (see [Reusing results](#reusing-results)). The
  baseline's duration sets the time limit of the mutants. There is one other case without a baseline: a package whose
  mutants are all killed again by the tests that killed them before. Only those tests run then, so another test of the
  package that fails without any mutation is not reported by that run.
- **Each test process runs in a copy of the module.** Tests of different mutants run at the same time, and a test that
  makes a file of a fixed name would fail for another and count as a kill. So every worker has its own copy of the
  module (of the `go.work` directory, if one applies), made with `clonefile` or `FICLONE` where the file system has it
  and file by file otherwise, without `.git` and `.gomu`, and what a test writes there is undone before the next run.
  The test binary is still built from your sources, so `runtime.Caller` leads to the source directory, not the copy.
  With the baseline gomu checks that the tests pass, and skip the same tests, in a copy and with several copies running
  at once, and says so in one line where they do not: tests that need what a copy leaves out run in the source
  directory (at most four at a time), and tests that share a port, a `/tmp` path or `$HOME`, or that change files of the
  source directory by their full paths, run one process at a time. A copy separates none of those, and what a test does
  only when the code is mutated is not foreseen: what it then writes through such a path goes to your tree, as with
  `go test`.
- **Timeouts and Ctrl-C leave nothing behind.** Test processes run in their own process group; at the time limit and on
  SIGINT, SIGTERM or SIGHUP (unless gomu was started ignoring it, as by `nohup`) the group is killed with `SIGKILL`,
  children included (on Windows, with `taskkill /T`). A second signal ends gomu at once. A process that leaves the group
  (`setsid`) is not reached. A gomu that is itself killed with `SIGKILL` can do none of this: on macOS and Windows it
  leaves a looping test running. On Linux a test binary with the memory watcher also limits its own CPU time
  (`RLIMIT_CPU`), to the time limit (plus 10s) on every CPU, so the kernel ends a test left looping, after seconds to
  hours of CPU time depending on the limit. A test that sleeps or waits uses none and stays. Tests cannot raise this
  limit.
- **A deadlock ends at once.** A mutant that removes an `Unlock`, a send or a `close` often leaves every goroutine
  asleep. The Go runtime says so and the run ends, long before its limit; the mutant is `TIMED_OUT`, as it would have
  been there, with `Test execution deadlocked` as its error. A deadlock the runtime cannot see (a timer is set, a
  goroutine waits for a signal, the network or a child process, the tests ask for `t.Deadline`, or you forward a
  `-timeout`) ends at the limit.
- **Temporary files go with the run.** A killed test cannot remove its `t.TempDir()`, so each test process gets a new
  temporary directory (`TMPDIR`; `TMP` and `TEMP` on Windows) that is removed with everything in it when the process
  ends. It is made inside your temporary directory, except that `/tmp` stands in for the long per-user one of macOS.
  Where the path would exceed 64 bytes, which leaves a test little room for a unix socket, tests keep your directory
  and what they leave stays there. A gomu that was itself killed is cleaned up after by the next one that the same user
  starts.
- **The memory of each test process is bounded.** A file that exists only in the build overlay makes a test binary with
  a mutant on exit once the Go runtime holds more than 1 GiB. The baseline is bounded too, and repeated with a higher
  bound if the original tests need more: mutants get four times the bound under which the original passed (1, 4, 16 or
  64 GiB). Such a mutant is `TIMED_OUT`, not `KILLED`: no test failed. The bound is per process, checked every 20ms (a
  process can overshoot it by one large allocation), applies whatever `--timeout` is, and does not count memory outside the
  Go runtime (cgo, `mmap`, the race detector's own) or in child processes that are not the test binary run again.

- **One mutant per distinct program.** Different mutators can produce the same change (for example
  `return "x"` is rewritten to `return ""` by both `return` and `string_literal`, and a block holding one
  statement is emptied by both `empty_block` and `statement_removal`). Such mutants are merged into one: it is built,
  tested and scored once, and lists every mutator that produced it (`--dry-run` shows `return+string_literal`; the
  JSON report has a `mutators` array next to `mutator`).
- **Compile errors are found without the go command.** Each package is loaded once together with its
  dependencies (from any module, not only the standard library) and a mutant is re-type-checked in memory. A mutant that
  does not compile (missing `return`, an unused variable or import, a duplicate `case`, ...) is reported `NOT_VIABLE`
  without running `go build` or `go test`. Packages that use cgo, or that do not compile before mutation, are
  still checked with `go build`.
- **Mutants are located by source position.** JSON mutants carry `startOffset`, `endOffset` and `nodeType`
  (and `operand` for a `return` with several results) that identify the exact node, so nested expressions such as
  `a && b && c` get one mutant per operator, each applied to its own operator.

## Mutation Types

### Arithmetic Mutations
- Replace `+` with `-`, `*`, `/`
- Replace `-` with `+`, `*`, `/`
- Replace `*` with `+`, `-`, `/`, `%`
- Replace `/` with `+`, `-`, `*`, `%`
- Replace `++` with `--` and vice versa

### Conditional Mutations
By default only the replacements that no test can tell apart from the others are generated: of the three cases of
`a` and `b` (less, equal, greater), `<=`, `!=` and `false` each change the result of `a < b` in exactly one, and every
other replacement changes it in a union of those cases, so a test that kills the three kills the rest. Fewer mutants
run faster and do not inflate the score (Just et al., ICST 2012). The rows below are for operands with an order
(integers, floats, strings):

| Original | Mutants |
|----------|---------|
| `a < b`  | `a <= b`, `a != b`, `false` |
| `a <= b` | `a < b`, `a == b`, `true` |
| `a > b`  | `a >= b`, `a != b`, `false` |
| `a >= b` | `a > b`, `a == b`, `true` |
| `a == b` | `a <= b`, `a >= b`, `false` |
| `a != b` | `a < b`, `a > b`, `true` |

Operands without an order (booleans, pointers, interfaces, structs, channels, ...) have no `<`, `<=`, `>` or `>=`:
`a == b` becomes `false` and `true`, and `a != b` becomes `true` and `false`. Where the type of the operands is not
known, this set is used. NaN breaks the argument for floats (it compares false with everything); the same set is
generated for them. With `--all-mutants` every comparison is replaced by each of the five other operators that
compiles, and never by `true` or `false`.

### Logical Mutations
- Replace `a && b` with `a`, `b`, `false` and `a == b`
- Replace `a || b` with `a`, `b`, `true` and `a != b`
- Remove `!` (NOT) operators

`a` alone still evaluates only `a`; `a == b` and `a != b` evaluate both operands. With `--all-mutants` `&&` and `||`
are only replaced by each other.

### Bitwise Mutations
- Replace `&` with `|`, `^`
- Replace `|` with `&`, `^`
- Replace `^` with `&`, `|`
- Replace `>>` with `<<`
- Replace `<<` with `>>`

### Invert Negatives Mutations
- Replace unary `-x` with unary `+x`

### Remove Self-Assignments Mutations
- Replace compound assignments (`+=`, `-=`, `*=`, `/=`, `%=`, `&=`, `|=`, `^=`, `<<=`, `>>=`, `&^=`) with simple assignment (`=`)

### Break and Continue Mutations
- Swap `break` and `continue` statements (label-less only)

### Boundary Value Mutations
- Replace integer literals `N` with `N+1` and `N-1` (surfaces weak off-by-one / boundary tests)

### String Literal Mutations
- Replace non-empty string literals with `""`
- Replace empty string literals with a non-empty placeholder
- Import paths are never mutated

### Loop Condition Mutations
- Replace `for` loop conditions with `true` and `false`

### Empty Block Mutations
- Remove all statements inside a block (e.g. `{ ... }` becomes `{}`)
- The body of a function or function literal that returns values is not emptied (it can only fail with `missing return`); the blocks nested in it still are

### Assignment Removal Mutations
- Remove assignment statements (`=`, `+=`, ...; short variable declarations `:=` are not targeted)

### Expression Removal Mutations
- Remove expression statements (e.g. function calls evaluated for their side effects)

### Statement Removal Mutations
- Remove increment/decrement (`i++`, `i--`), `defer`, `go`, and channel send (`ch <- v`) statements

### Switch Mutations
- Remove all statements from a non-empty `case`/`default` clause body (e.g. `switch err { case nil: default: return err }` becomes `switch err { case nil: default: }`)
- Covers tagged and tagless expression switches; empty clauses produce no mutant
- Clause deletion and forced case selection are out of scope
- Type-switch clauses are mutated the same way, but a clause that was the only user of the switch variable becomes a compile error and is reported `NOT_VIABLE`
- The switch tag expression is never re-evaluated

## Mutants That Are Not Generated

A survivor should mean that a test is missing. gomu leaves out the mutants below, decided from type
information (`go/types`): nothing is left out in a file whose types could not be resolved, and a
function that merely shares a name with one of the standard library is mutated. `--all-mutants`
generates all of them, and `--dry-run` says how many were left out.

No test can tell these from the original:

| Rule | Not mutated |
|------|-------------|
| `equivalent_comparison` | A comparison with a constant changed into one that gives the same result for every value the other side can have: `len(x) == 0` into `len(x) <= 0`, `x&0xe0 == 0xe0` into `>=`, `s != ""` into `s > ""` |
| `disjoint_bits` | `|` and `^` exchanged where the operands share no bit, as in `int(hi)<<8 \| int(lo)` |
| `exclusive_operands` | `c == 'a' \|\| c == 'b'` into `!=`, and `c != 'a' && c != 'b'` into `==` |
| `counting_loop` | `<` into `!=` in a loop that cannot step over its bound, such as `for i := 0; i < len(s); i++` |
| `identity_operand` | An operator exchanged for one that gives the same with its constant: `x * 1` and `x / 1`, `x + 0` and `x - 0` |
| `unobserved` | The index of `_ = array[i]`, and the end of a slice of an array from which `encoding/binary` or `hex.Encode` only use the start |
| `same_argument` | A standard library argument changed into one that means the same: the `bitSize` 64 of `strconv.ParseFloat`, a negative precision or count |
| `same_value` | A returned `0x0` or `0.0` replaced by `0` |

Another mutant that is kept stands for these:

| Rule | Not mutated |
|------|-------------|
| `repeated_comparison` | A comparison with a constant that gives the results of another mutant: `x < 10` into `x < 11`, which is `x <= 10` |
| `false_if_condition` | Forcing the condition of an `if` without `else` to `false` where the emptied body behaves the same: a test that kills the one kills the other. It stays where the condition calls a function, or where the emptied body would not compile |
| `identity_operand` | The second of two operators that both give `x`, as `x*1` and `x/1` for `x+1` |

One rule is a judgement, not a proof:

| Rule | Not mutated |
|------|-------------|
| `repeated_table_value` | A number that appears four times or more in one array or slice literal is mutated at its first place only. The other places can be killed, by the same kind of test: one that reads every entry of the table |

## Ignoring Mutants

A `//gomu:ignore` comment silences the mutants you have decided not to test:

```go
n := make([]byte, 0, 64) //gomu:ignore:boundary_value the capacity is only a hint

//gomu:ignore the next line
debug = false

// dump writes the state for a person to read.
//
//gomu:ignore
func dump() { ... }
```

The form is `//gomu:ignore[:mutator,...] [reason]`, with the mutator names of `gomu run --list`. At the
end of a line it covers the mutants that begin on that line, on a line of its own those that begin on
the line after the comment, and in the doc comment of a function all of that function's. A change
that several mutators produce is ignored only when all of them are named. Ignored mutants are not
run or counted, `gomu survivors` no longer lists them, and `--dry-run` says how many there are. A
name that no mutator has is warned about.

## CI/CD Integration

### GitHub Actions

```yaml
name: Mutation Testing

on:
  pull_request:

jobs:
  mutation-test:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      pull-requests: write # the comment with the survivors
      issues: write

    steps:
      - uses: actions/checkout@v4
      - uses: sivchari/gomu@main
        with:
          threshold: '80'
```

The action uses the Go version of `go.mod`, compares with the base of the pull request, uploads
the report, and keeps the results: after the next push only the mutants that push can affect run
again. A workflow that calls `gomu run` itself has to cache `.gomu/`, or it runs every mutant each
time.

### The pull request comment and the report

In CI mode on a pull request, gomu keeps one comment and updates it on every push. It lists the mutants the tests did
not catch: the survivors by file, each with a link to its line at the head commit, what the mutant changes and its ID,
conditions first and changed strings last; then the lines no test runs. A list too long for a GitHub comment is cut
from the end, and the comment says how many are left out.

In CI mode `mutation-report.json` is written for `--output` `json`, `html` and `text`. It is the report of
`--output json` (with the verdict of each mutant under `results`, and `mutationScore`, `survivedMutants` and the other
totals at the top) plus `qualityGatePassed` and `qualityGateReason`.

The comment is posted when `CI_MODE=true`, `GITHUB_PR_NUMBER`, `GITHUB_REPOSITORY` and a token are set. The action
sets them. When you run `gomu run --ci-mode` or `gomu merge --ci-mode` yourself, pass the token in `GOMU_GITHUB_TOKEN`:

- gomu removes `GOMU_GITHUB_TOKEN` from its environment as it starts, so the tests it runs, and the mutants in them,
  do not get it. This keeps a test from using it by accident; it is not a sandbox against code that goes looking for it.
- `GITHUB_TOKEN` is used when `GOMU_GITHUB_TOKEN` is not set. It stays visible to the tests, as with `go test`.
- gomu v0.3.0 and older read only `GITHUB_TOKEN`.

### Splitting a run over machines

`--shard i/n` runs the i-th of n parts of a run, and `gomu merge` puts the reports of the parts together:

```bash
gomu run --shard 1/4     # ... and 2/4, 3/4, 4/4, each on a machine of its own
gomu merge reports/      # every mutation-report.json in and below reports/
```

- The mutants are shared out by what they are alone, so machines that check out the same commit agree without
  talking to each other. The mutants of one package are dealt out over the parts, so that each takes about as long;
  a package with fewer than 40 mutants stays in one part, since every part that has some of a package has to build it
  and run its tests once.
- A part writes `mutation-report.json` whatever `--output` says. It does not enforce the threshold or comment on the
  pull request: `gomu merge` does both, with `--threshold`, `--fail-on-gate`, `--ci-mode` and `--output` as `gomu run`
  has them.
- `gomu merge` fails (exit 2) unless every part is there exactly once and all of them ran the same mutants of the same
  code with the same gomu, Go toolchain and options. Tests that write into `testdata` make the code differ between
  machines.
- Where a report has its part's `.gomu/results.json` beside it, `gomu merge` stores those verdicts in `.gomu/`, so
  that the next run of any part can reuse all of them.
- `--shard` works with `--changed-lines`, `--base-sha`, `--incremental=false`, `--dry-run` (which lists the part's
  mutants) and `--verify` (which checks mutants of the part), but not with `--only`.

With the GitHub Action, run the parts as a matrix and merge in a job of its own:

```yaml
name: Mutation Testing

on:
  pull_request:
    branches: [main]

jobs:
  mutation:
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix:
        shard: [1, 2, 3, 4]
    steps:
      - uses: actions/checkout@v4
      - uses: sivchari/gomu@main # needs the action and a gomu that have shard
        with:
          shard: ${{ matrix.shard }}/4

  mutation-gate:
    needs: mutation
    # Runs although a part failed, and fails then. A skipped job would count as
    # a passed check.
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    permissions:
      contents: read
      pull-requests: write
      issues: write
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - run: go install github.com/sivchari/gomu/cmd/gomu@latest # the parts' version
      - uses: actions/download-artifact@v4
        with:
          pattern: mutation-report-shard-*
          path: ${{ runner.temp }}/parts
      - run: gomu merge --ci-mode --threshold 80 --output json "$RUNNER_TEMP/parts"
        env:
          CI_MODE: true
          GITHUB_PR_NUMBER: ${{ github.event.number }}
          GOMU_GITHUB_TOKEN: ${{ github.token }} # GITHUB_TOKEN for gomu v0.3.0 and older
      - uses: actions/upload-artifact@v4
        if: ${{ !cancelled() }}
        with:
          name: mutation-report
          path: mutation-report.json
      # Every part restores this first, and so has the results of all of them.
      - uses: actions/cache/save@v4
        if: ${{ !cancelled() }}
        with:
          path: ./.gomu # the path the action caches, written the same way
          key: ${{ runner.os }}-gomu-results-merged-${{ github.run_id }}-${{ github.run_attempt }}
```

The parts and the merge need the same gomu: `latest` can change between them, so name a version to be sure.

### Quality Gates

Quality gates automatically fail the build (exit code 1) when mutation score falls below threshold. A threshold given
with `--threshold` is enforced with or without `--ci-mode`. Without the flag, only `--ci-mode` enforces the default of
80%, so that a first `gomu run` does not fail:

- Mutation score = (killed + timed out) / (total - not viable - errors); `NOT_VIABLE` and `ERROR` mutants never exercised the tests, so they are excluded; `NOT_COVERED` mutants (no test runs the code) stay in, as survivors do
- Configurable minimum mutation score via `--threshold`
- Fail or continue build via `--fail-on-gate`
- Detailed failure reporting in CI output

## Example Output

### Console Output
```
Running mutation testing with the following settings:
  Packages: ./...
  CI Mode: true
  Workers: 4
  Timeout: 600 seconds
  Output: json
  Incremental: true
  Engine: schemata
  Threshold: 80.0%
  Fail on Gate: true

Processing 2 file(s)...
[1/2] calculator.go (96 mutants)
[2/2] utils.go (40 mutants)
Reused 112 of 136 results from the last run; --fresh reruns them
Quality Gate: PASSED (Score: 84.4%, (killed + timed out) / (total - not viable - errors))

Mutation testing completed successfully
```

### HTML Report

The HTML report provides:
- Interactive mutation score dashboard
- File-by-file mutation breakdown
- Survived mutant details with code snippets
- Quality gate status and recommendations

## Reusing results

gomu keeps the verdict of every mutant in `.gomu/results.json` in the module root, and a
later run takes it over instead of running the mutant again. Add `.gomu/` to `.gitignore`,
or cache it in CI (the GitHub Action does).

A mutant is identified by its file, its function, what is changed into what, and how many
identical changes precede it in that function: not by its line, so code added elsewhere
does not renumber it.

Its stored verdict is reused when what the verdict depends on is unchanged. That is
followed function by function. While the tests of a package run, gomu records which
functions of the package (test files included) each test enters, and stores with a verdict
the hash of every function the tests that judged the mutant entered, and of the function
that holds it. A later run takes the verdict over when

- the **global inputs** of the package are unchanged, and
- every one of those functions is unchanged, and
- for `SURVIVED` and `NOT_COVERED`, the package's test functions are unchanged too, since a
  test that is added or edited might kill the mutant. A `KILLED` verdict stays while its
  killer and everything it runs are as they were.

So adding a function no test runs, editing a comment, or reformatting reruns nothing, and
editing one function reruns the mutants whose tests enter it. Functions are hashed from
their syntax, so comments and layout do not count, except the `// Output:` comment of an
example, which `go test` checks. The hash of a function also covers the imports of its file.

The global inputs are everything that is not one function's: the package's type, constant
and variable declarations (struct tags included), its `init` functions, the set of methods
of each type, blank imports and compiler directives such as `//go:embed`, and its other
files (assembly, cgo, embedded files); the contents of every file the package is built
with that belongs to the module (or to a `replace`d local directory), and the version of
every other dependency; `go.mod`, `go.sum` and `go.work`; the package's `testdata`
directory; the Go version, `GOOS`, `GOARCH` and the level of the architecture (`GOAMD64` and
the like), `CGO_ENABLED`, the C compiler and its flags (`CC`, `CGO_CFLAGS` and the like),
`GOFLAGS`, `GOEXPERIMENT`, `GOFIPS140`, the flags after `--`, and the gomu version and options
that change a verdict (`--timeout`, `--engine`, `--select-tests`, `--all-mutants`). A change to
any of these reruns the package, and a change to a package reruns the packages that import it.

A mutant that every test runs (code that runs while the package is set up, or in a
goroutine, or very often) and a mutant that is built on its own depend on every function any
test enters. When the functions cannot be recorded (`--engine overlay`,
`--select-tests=false`, a test flag that selects tests), the verdicts depend on the whole
package, and any change to it reruns them.

`KILLED`, `SURVIVED`, `NOT_COVERED`, `TIMED_OUT` and `NOT_VIABLE` are reused; `ERROR` never
is. A test run that is ended from outside (a `SIGKILL`, `SIGTERM`, `SIGINT` or `SIGHUP` that gomu
did not send, say by the OOM killer or a CI runner) is an `ERROR`, not a kill, and runs again
next time; Windows does not say that a process was ended this way. What cannot be seen is not part of the hashes of
a verdict: environment variables a test reads, services it calls, and files it reads that are
not among those above, such as one beside `testdata` or outside the module. Run with `--fresh`
after changing those.

The tests of a package are not run again either, where nothing they were given has changed.
gomu runs them without any mutation with `-test.testlogfile`, the log `go test` caches its
results by, and stores with the results the hash of everything above, the environment variables
and files the tests asked for, and a hash of their values. A later run that finds all of them as
they were, and has no mutant of the package to run, leaves the tests alone and says so:

```
Did not rerun the tests of 3 package(s), unchanged since they passed
```

Files are compared by content, not by time, so a new checkout in CI finds them unchanged, and
files outside the module count too. Not counted are the temporary directory gomu gives each test
process, the Go build and module caches, `/dev`, `/proc`, `/sys` and `.gomu/`. The tests also
run as before when the results do not say they passed, when they failed since, when only the
killing tests ran (below), when a file they read was written while they ran (so tests that
rewrite a file of the source tree run each time), when what they read is too much to hash (more
than 10,000 names, a file over 64 MiB, 256 MiB in all), and with `-count` or `-shuffle` after
`--`.

As with Go's test cache, nothing is known of what a test is given some other way: the network,
a database, the clock, and what the processes it starts read. A test that runs `go build`, git
or its own binary is skipped although a file only that process reads has changed; the program
it starts is watched, and so is the source of the package and what it imports. Run with
`--fresh` after changing anything else.

What the tests of an [importing package](#how-mutants-are-built-and-checked) said of a mutant
is kept per importer, with a hash of the importer's files, its test files and `testdata`, and
everything it is built from. It is taken over while that hash is the same; an importer that is
new or has changed is asked, and one is only asked while no other's kill still stands.
`ERROR` is not kept. As for a package of its own, the tests of an importer whose answers are
taken over run again, without a mutation, unless they passed with just what is there now. A
package whose tests do not pass without any mutation takes no part and what it answered before
is dropped, so it is tried again by every run that needs an answer. `--fresh` and `--only` ask
every importer again. A part of a split run keeps its answers with its results, which
`gomu merge` combines without running anything.

When a mutant has to run again, the test that killed it last time runs first, alone; if it
fails again the mutant is killed without running the others. The name of that test is kept
when the verdict is not, also across gomu versions.

A package can then be done without its other tests, so a slow one among them is not waited
for. Before anything else of the package runs, each of those tests runs by itself in a copy
of the module: it has to pass without the mutant, run the mutant's code, fail with the
mutant, pass without it once more, and leave the source directory as it was. If that holds
for every mutant that has to run, the package's tests are not run as a whole, and
`coveredBy` of these mutants names only the test that killed them. Otherwise the package is
run as usual for the mutants that are left. This is not tried when the package keeps a
`SURVIVED`, `NOT_COVERED` or `TIMED_OUT` verdict, has a mutant that no run saw killed, has
more than 32 mutants to run or ones whose kills took more than 5s together, or with
`--verify`, `--select-tests=false` or a test flag that selects tests.

Every verdict is written as soon as it is reached, so a run that is interrupted (Ctrl+C, a
CI timeout, a crash) keeps what it had decided, and the next run continues from there and
says how many results it took over. Verdicts are appended to `.gomu/results.journal`, which
is folded into `results.json` after each package. A lock (`.gomu/results.lock`) lets several
gomu processes work in one module without losing each other's results.

The report covers every file of the run, reused results included. They are marked
`"reused": true` in the JSON report, and the console says how many were taken over.

`--incremental`, `--base-branch` and `--base-sha` only choose which files are in the run
(see [What a run mutates](#what-a-run-mutates)). They do not decide what is reused.

## Working with a coding agent

gomu never calls an LLM. It prints what an agent (or a person) needs to close a gap in the
tests, and lets them check the result in seconds. The loop is:

```bash
gomu run                       # 1. run once; the results are stored in .gomu/results.json
gomu survivors                 # 2. read the mutants the tests did not catch
# 3. write a test that fails with the change shown and passes without it
gomu run --only a1b2c3d4e5f6   # 4. check that mutant alone; repeat from 3 until it is KILLED
```

`gomu survivors [packages]` reads the stored results and runs no tests. It lists the mutants that
`SURVIVED` and those that are `NOT_COVERED` (no test runs their line), grouped by file and
ordered by line. Packages, written as for `gomu run` (see [Choosing packages](#choosing-packages)),
limit the list. In the text format, changes to the same code that the same test would catch (a
constant made one larger and one smaller) share one block with all their IDs; `--format json`
keeps one object per mutant. Each block gives the ID, where
the change is, the line before (`-`) and after (`+`) the change, the tests that run the line, and
the command that checks it. `Change:` says in words what the mutant does and `Missing:` which
test case would catch it. For comparisons and `&&` / `||` the case is derived exactly, by
comparing the original and the mutant over every case (operands less, equal or greater; or
every truth value of the operands). For other kinds `Missing:` states what no test checks. A
mutant in code no test runs has no `Missing:` line. The header counts the mutants that survived and those in code no
test runs separately:

```
1 mutant survived: the tests still pass when the code is changed as shown.
Add or extend a test that fails with the change and passes without it.
Do not change the code under test. Check the mutant with the command shown.

ae99fb6b0022  limit/limit.go:5  Below  conditional
    4 | func Below(v, max int) bool {
  - 5 | 	return v < max
  + 5 | 	return v <= max
    6 | }
  Change: `v < max` became `v <= max`.
  Missing: a test where v == max (expects false).
  Tests that run this line: TestBelow
  Check: gomu run --only ae99fb6b0022
```

A mutant whose code has changed since it was recorded is listed as `[stale]`, without a change
or a check command, instead of being hidden: `gomu run` refreshes it.

`--format json` prints an array of objects with stable fields:

| Field | Meaning |
|-------|---------|
| `id` | The ID to pass to `gomu run --only` |
| `status` | `SURVIVED` or `NOT_COVERED` |
| `file`, `line`, `column` | Where the change is in the current source (`file` is relative to the module root; for a stale mutant `line` is the recorded one and `column` is 0) |
| `function` | The enclosing function (`Name` or `Recv.Name`), empty outside any function |
| `mutator`, `original`, `mutated` | The mutator, and what it changes into what |
| `before`, `after` | The changed lines of the current source without and with the change, joined by newlines; empty if stale. `after` is also empty when the change deletes the line |
| `change` | What the mutant does, in words; empty if stale |
| `missing` | The test case that would catch the mutant, or what no test checks; empty if stale or if no test runs the code |
| `removed` | `true` if the change deletes the line (the text format shows `(line removed)` after the `+`) |
| `coveredBy` | The tests that run the changed code (`[]` if none, or if the run did not record them) |
| `stale` | `true` if the code of the mutant is no longer in the source |
| `command` | The command that checks it: `gomu run --only ID`, or `gomu run` if stale |

`gomu survivors` and `gomu run --only` follow the mutant set of the last run: after a run with
`--all-mutants` they work on the full set without the flag, and after a run without it the
survivors that only the full set has are no longer listed.

`gomu run --only ID[,ID...]` (also repeatable: `--only A --only B`) runs just those mutants,
whatever is stored for them, and updates only their entries in `.gomu/results.json`. The store
tells which files to analyze. It prints one line each:

```
a1b2c3d4e5f6 KILLED by TestBelowEqual
9f8e7d6c5b4a SURVIVED
```

The exit code says whether all of them were killed, so a script or an agent can loop on it
(see [Exit codes](#exit-codes)).

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.

## License

MIT License - see [LICENSE](LICENSE) file for details.

## Acknowledgments

- Inspired by [PITest](https://pitest.org/) for Java
- Builds upon research in mutation testing
- Thanks to the Go community for excellent tooling
