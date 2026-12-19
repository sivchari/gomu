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
- **History Tracking**: JSON-based incremental analysis for faster reruns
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

1. **Run on current directory:**
```bash
gomu run
```

2. **Run in CI environment:**
```bash
gomu run --ci-mode
```

3. **Run on specific directory:**
```bash
gomu run ./pkg/mypackage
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

- `gomu run [path]` - Run mutation testing on the specified path (default: current directory)
- `gomu version` - Show version information

### Run Command Options

| Flag | Default | Description |
|------|---------|-------------|
| `--ci-mode` | `false` | Enable CI mode with quality gates and GitHub integration |
| `--threshold` | `80.0` | Minimum mutation score threshold (0-100) |
| `--workers` | `4` | Number of parallel workers |
| `--timeout` | `30` | Test timeout in seconds. Left at its default it is an upper bound: a package's mutants are given ten times as long as its tests take on the original code (at least 2s). Set explicitly it is the limit of every run |
| `--engine` | `schemata` | How mutants are built and run: `schemata` (build each package once, switch mutants on at run time) or `overlay` (build one program per mutant with `go test -overlay`) |
| `--select-tests` | `true` | Run each mutant only against the tests that run its code (see below). `false` runs every test for every mutant |
| `--all-mutants` | `false` | Generate every replacement of a comparison and of `&&` / `||` (see Conditional and Logical Mutations), not only the minimal set |
| `--verify` | `0` | Run this many randomly chosen mutants decided by the `schemata` engine through the `overlay` engine as well; where the two disagree a warning is printed and the overlay result is used |
| `--incremental` | `true` | Only test changed files; `false` runs all files and ignores history |
| `--base-branch` | `main` | Base branch for incremental analysis |
| `--base-sha` | | Base commit SHA for incremental analysis. Changed files are computed with a tree diff against it, so no git history is needed; takes precedence over `--base-branch` |
| `--output` | `console` | Output format (console, json, html, text) |
| `--fail-on-gate` | `true` | Fail build when quality gate is not met |
| `--include-generated` | `false` | Include files marked with the standard Go generated-code comment (`// Code generated ... DO NOT EDIT.`) as mutation targets |
| `-v, --verbose` | `false` | Verbose output |

### Examples

```bash
# Basic run with default settings
gomu run

# Run with custom threshold
gomu run --threshold 85.0

# Run in CI mode with HTML output
gomu run --ci-mode --output html

# Run with more workers and longer timeout
gomu run --workers 8 --timeout 60

# Run on specific package with verbose output
gomu run ./internal/mypackage -v

# Disable incremental analysis (run all files, ignoring history)
gomu run --incremental=false
```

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

gomu's own `--timeout` (a per-mutant execution timeout) still applies on top of any `-timeout`
forwarded after `--`.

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
  how long the selected tests took. A test that kills a mutant is run once alone with no mutant on; if it fails, it
  needed another test, and the mutant is run against every test instead. A mutant that only the leftover state of a
  test that does not reach it exposes (a global one test sets and another reads) survives with selection and is killed
  without it; `--verify` reports such mutants as disagreements. A `-run`, `-skip`, `-fuzz`, `-bench` or `-list` test
  flag leaves the choice of tests to you, and then every test runs for each mutant.
- **A baseline comes first.** Before the mutants of a package are run, its tests are run once with no mutant (the test
  binary with `GOMU_ACTIVE` unset, or plain `go test` for mutants built on their own, and with `--engine=overlay`).
  If they fail, every mutant of the package is reported `ERROR`: nothing is counted as killed by a failure that was there
  before. The baseline's duration sets the time limit of the mutants.
- **Timeouts and Ctrl-C leave nothing behind.** Test processes run in their own process group; at the time limit and on
  an interrupt the group is killed with `SIGKILL`, children included.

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

## CI/CD Integration

### GitHub Actions

```yaml
name: Mutation Testing

on:
  pull_request:
    branches: [main]

jobs:
  mutation-test:
    runs-on: ubuntu-latest

    steps:
    - uses: actions/checkout@v4

    - name: Fetch base commit
      run: git fetch --depth=1 origin ${{ github.event.pull_request.base.sha }}

    - name: Set up Go
      uses: actions/setup-go@v5
      with:
        go-version: '1.21'

    - name: Install gomu
      run: go install github.com/sivchari/gomu/cmd/gomu@latest

    - name: Run mutation testing
      run: gomu run --ci-mode --threshold 80.0 --base-sha ${{ github.event.pull_request.base.sha }}

    - name: Upload mutation report
      uses: actions/upload-artifact@v4
      if: always()
      with:
        name: mutation-report
        path: |
          mutation-report.html
          mutation-report.json
```

### Quality Gates

Quality gates automatically fail the build when mutation score falls below threshold:

- Mutation score = (killed + timed out) / (total - not viable - errors); `NOT_VIABLE` and `ERROR` mutants never exercised the tests, so they are excluded; `NOT_COVERED` mutants (no test runs the code) stay in, as survivors do
- Configurable minimum mutation score via `--threshold`
- Fail or continue build via `--fail-on-gate`
- Detailed failure reporting in CI output

## Example Output

### Console Output
```
Running mutation testing with the following settings:
  Path: .
  CI Mode: true
  Workers: 4
  Timeout: 30 seconds
  Output: json
  Incremental: true
  Base Branch: main
  Threshold: 80.0%
  Fail on Gate: true

Analyzing files for changes...
Incremental Analysis Report
==========================
- src/calculator.go - File content changed
- src/utils.go - No previous history

Summary: 2 files need testing, 3 files skipped
Performance improvement: 60.0% files skipped

Running mutation testing on 2 files...
Quality Gate: PASSED (Score: 84.4%, (killed + timed out) / (total - not viable - errors))

Mutation testing completed successfully
```

### HTML Report

The HTML report provides:
- Interactive mutation score dashboard
- File-by-file mutation breakdown
- Survived mutant details with code snippets
- Quality gate status and recommendations

## Incremental Analysis

gomu features PITest-inspired incremental analysis that dramatically speeds up repeated runs:

1. **File Hashing**: Tracks changes to source files and tests
2. **Git Integration**: Automatically detects changed files since last commit
3. **Result Caching**: Reuses previous results for unchanged code
4. **JSON Storage**: Transparent, debuggable history format (`.gomu_history.json`)

This can reduce execution time from minutes to seconds on large codebases.

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.

## License

MIT License - see [LICENSE](LICENSE) file for details.

## Acknowledgments

- Inspired by [PITest](https://pitest.org/) for Java
- Builds upon research in mutation testing
- Thanks to the Go community for excellent tooling
