# Changelog

## [v0.3.1](https://github.com/sivchari/gomu/compare/v0.3.0...v0.3.1) - 2026-12-26

- update Go1.26 by @sivchari in https://github.com/sivchari/gomu/pull/130
- fix Waitgroup.Go by @sivchari in https://github.com/sivchari/gomu/pull/132
- fix: display mutator names in run output and HTML report by @sivchari in https://github.com/sivchari/gomu/pull/133
- fix: exclude ERROR mutants from the mutation score and count TIMED_OUT as detected by @sivchari in https://github.com/sivchari/gomu/pull/134
- fix: report killed and survived mutants in the action outputs by @sivchari in https://github.com/sivchari/gomu/pull/135
- fix: invalidate history when any test file in the package changes by @sivchari in https://github.com/sivchari/gomu/pull/136
- fix: mutate only files included in the active build by @sivchari in https://github.com/sivchari/gomu/pull/137
- fix: synchronize JSON killed mutant count with statistics by @IlyasYOY in https://github.com/sivchari/gomu/pull/121
- test: give the dry-run analysis test a mutator by @sivchari in https://github.com/sivchari/gomu/pull/138
- docs: drop the manual Unreleased section from the changelog by @sivchari in https://github.com/sivchari/gomu/pull/139
- perf: switch case values, constants, post statements and switch bodies at run time by @sivchari in https://github.com/sivchari/gomu/pull/157
- fix: bound the memory of mutant runs and leave no test process behind by @sivchari in https://github.com/sivchari/gomu/pull/159
- perf: keep every worker busy and results safe by @sivchari in https://github.com/sivchari/gomu/pull/163
- feat: restrict mutation testing to changed lines by @sivchari in https://github.com/sivchari/gomu/pull/164
- perf(execution): run the quick tests of a mutant ahead of the slow ones by @sivchari in https://github.com/sivchari/gomu/pull/165
- ci: mutate only the changed lines in the self mutation run by @sivchari in https://github.com/sivchari/gomu/pull/166
- test: split and parallelize the slow engine tests by @sivchari in https://github.com/sivchari/gomu/pull/167
- fix(execution): copy again when the source changes while it is copied by @sivchari in https://github.com/sivchari/gomu/pull/169
- fix(execution): tell writes of the source run from writes of the copies by @sivchari in https://github.com/sivchari/gomu/pull/170
- feat: add gomu watch by @sivchari in https://github.com/sivchari/gomu/pull/168
- test(gomu): share the first run between the reuse and --only tests by @sivchari in https://github.com/sivchari/gomu/pull/172
- feat: split a run over machines with --shard and gomu merge by @sivchari in https://github.com/sivchari/gomu/pull/174
- perf(action): skip the extra test run and keep the results of failed runs by @sivchari in https://github.com/sivchari/gomu/pull/175
- feat(ci): list the mutants the tests did not catch in the pull request comment by @sivchari in https://github.com/sivchari/gomu/pull/176
- fix: keep the token gomu comments with from the tests it runs by @sivchari in https://github.com/sivchari/gomu/pull/177
- perf(action): cache the Go modules once by @sivchari in https://github.com/sivchari/gomu/pull/178
- perf(analysis): list the inputs without stamping the repository's state by @sivchari in https://github.com/sivchari/gomu/pull/179
- test: compare the schemata engine with recorded verdicts by @sivchari in https://github.com/sivchari/gomu/pull/180
- test: share nested builds between runs by @sivchari in https://github.com/sivchari/gomu/pull/183
- test(execution): check the recorded overlay verdicts in their own package by @sivchari in https://github.com/sivchari/gomu/pull/184
- fix(execution): count parallel subtests in the time of a test by @sivchari in https://github.com/sivchari/gomu/pull/185
- perf: spend less time on set-up in small runs by @sivchari in https://github.com/sivchari/gomu/pull/181
- ci: split mutation testing over four machines by @sivchari in https://github.com/sivchari/gomu/pull/189
- perf: kill a mutant again by its earlier killer before the package's tests by @sivchari in https://github.com/sivchari/gomu/pull/187
- fix(execution): keep the one copy when a check of copies decides nothing by @sivchari in https://github.com/sivchari/gomu/pull/190

## [v0.3.0](https://github.com/sivchari/gomu/compare/v0.2.1...v0.3.0) - 2026-10-17

- feat: add invert negatives mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/78
- feat: add remove self-assignments mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/79
- feat: add break and continue mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/80
- feat: add boundary value mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/81
- feat: add string literal mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/82
- feat: add loop condition mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/83
- feat: add empty block mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/84
- feat: add assignment removal mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/85
- feat: add expression removal mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/86
- feat: add statement removal mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/87
- feat: add `--list` and `--dry-run` flags to `gomu run` by @xen0l in https://github.com/sivchari/gomu/pull/91
- fix: address PR #91 code review findings for --list/--dry-run by @sivchari in https://github.com/sivchari/gomu/pull/92
- feat: skip generated Go files by default by @sivchari in https://github.com/sivchari/gomu/pull/101
- feat: detect error returns by type instead of variable name by @sivchari in https://github.com/sivchari/gomu/pull/102
- feat: forward go test flags after -- by @sivchari in https://github.com/sivchari/gomu/pull/103
- feat: add switch case body removal mutation operator by @sivchari in https://github.com/sivchari/gomu/pull/104
- test: PR 1 - test hygiene cleanup by @sivchari in https://github.com/sivchari/gomu/pull/105
- Add golden-driven mutator test and extract ApplyMutantToSource by @sivchari in https://github.com/sivchari/gomu/pull/106
- test: replace per-mutator table tests with golden and contract tests by @sivchari in https://github.com/sivchari/gomu/pull/107
- test: golden tests for pure output formatters by @sivchari in https://github.com/sivchari/gomu/pull/108
- feat: scaffold golden test input instead of a table test file by @sivchari in https://github.com/sivchari/gomu/pull/109
- fix: ignore only the root gomu binary by @sivchari in https://github.com/sivchari/gomu/pull/110
- fix: only generate return mutants for bool literals and non-zero values by @sivchari in https://github.com/sivchari/gomu/pull/114
- fix: validate node eligibility in branch and logical mutators by @sivchari in https://github.com/sivchari/gomu/pull/115
- fix: keep literal formatting in boundary mutants and cover missing assign operators by @sivchari in https://github.com/sivchari/gomu/pull/116
- fix: --incremental=false no longer skips files by history by @sivchari in https://github.com/sivchari/gomu/pull/124
- fix: unique mutant IDs and no compile-check binary in the working tree by @sivchari in https://github.com/sivchari/gomu/pull/122
- feat: incremental analysis without full git history (--base-sha) by @sivchari in https://github.com/sivchari/gomu/pull/123
- fix: history test hash comparison always reported changes by @sivchari in https://github.com/sivchari/gomu/pull/125
- fix: classify go test outcomes correctly and quiet CLI errors by @sivchari in https://github.com/sivchari/gomu/pull/127
- fix: show the same mutation score in the PR comment and reports as the quality gate by @sivchari in https://github.com/sivchari/gomu/pull/126
- fix: relative paths in the HTML report and no hardcoded cmd/ exclusion by @sivchari in https://github.com/sivchari/gomu/pull/128
- release v0.3.0 by @sivchari in https://github.com/sivchari/gomu/pull/129

## [v0.2.1](https://github.com/sivchari/gomu/compare/v0.2.0...v0.2.1) - 2026-05-29
- fix: scope test execution to same package by @sivchari in https://github.com/sivchari/gomu/pull/71
- fix: distinguish compilation timeout from compilation error by @sivchari in https://github.com/sivchari/gomu/pull/73
- fix: align mutant position recording with Apply node expectations by @sivchari in https://github.com/sivchari/gomu/pull/74
- test: add integration tests for remaining mutator types by @sivchari in https://github.com/sivchari/gomu/pull/75
- fix: skip testdata and vendor in incremental file discovery by @sivchari in https://github.com/sivchari/gomu/pull/77

## [v0.2.0](https://github.com/sivchari/gomu/compare/v0.1.0...v0.2.0) - 2026-03-24
- docs: remove redundant documentation files by @sivchari in https://github.com/sivchari/gomu/pull/51
- fix: pass quality gate when no mutants are generated by @sivchari in https://github.com/sivchari/gomu/pull/53
- fix: filter non-arithmetic operators in ArithmeticMutator.CanMutate by @sivchari in https://github.com/sivchari/gomu/pull/54
- fix: use SHA256 for calculateFileHash instead of file length by @sivchari in https://github.com/sivchari/gomu/pull/55
- refactor: remove stub RunOnFiles, NewEngine, and related types by @sivchari in https://github.com/sivchari/gomu/pull/56
- fix: remove unimplemented NOT removal mutation from LogicalMutator by @sivchari in https://github.com/sivchari/gomu/pull/57
- refactor: use mutation type constants instead of string literals by @sivchari in https://github.com/sivchari/gomu/pull/58
- refactor: consolidate stringToToken into a single shared function by @sivchari in https://github.com/sivchari/gomu/pull/59
- refactor: deduplicate parsePackageFiles and parseAndTypeCheck by @sivchari in https://github.com/sivchari/gomu/pull/60
- fix: pass baseBranch parameter instead of hardcoding main by @sivchari in https://github.com/sivchari/gomu/pull/61
- test: add regression tests for issue #33 and #34 by @sivchari in https://github.com/sivchari/gomu/pull/62
- feat: implement NOT removal mutation with CursorApplier interface by @sivchari in https://github.com/sivchari/gomu/pull/63
- feat: add ReturnMutator for return statement mutations by @sivchari in https://github.com/sivchari/gomu/pull/64
- feat: add BranchMutator for if-statement condition mutations by @sivchari in https://github.com/sivchari/gomu/pull/65
- feat: add ErrorHandlingMutator for error return value mutations by @sivchari in https://github.com/sivchari/gomu/pull/66
- release v0.2.0 by @sivchari in https://github.com/sivchari/gomu/pull/67

## [v0.1.0](https://github.com/sivchari/gomu/commits/v0.1.0) - 2026-02-20
- handle mutation by @sivchari in https://github.com/sivchari/gomu/pull/1
- Introduce suite test by @sivchari in https://github.com/sivchari/gomu/pull/2
- implement HTML report generation with text/template by @sivchari in https://github.com/sivchari/gomu/pull/23
- implement incremental analysis for mutation testing by @sivchari in https://github.com/sivchari/gomu/pull/24
- add goreleaser by @sivchari in https://github.com/sivchari/gomu/pull/25
- Integrate cicd by @sivchari in https://github.com/sivchari/gomu/pull/28
- update ui by @sivchari in https://github.com/sivchari/gomu/pull/29
- introduce validator by @sivchari in https://github.com/sivchari/gomu/pull/30
- enable mutation test by @sivchari in https://github.com/sivchari/gomu/pull/32
- Simplify config by @sivchari in https://github.com/sivchari/gomu/pull/35
- Introduce registry to maintain easily by @sivchari in https://github.com/sivchari/gomu/pull/36
- add test for improve threshold by @sivchari in https://github.com/sivchari/gomu/pull/37
- update docs by @sivchari in https://github.com/sivchari/gomu/pull/38
- implement bitwise by @sivchari in https://github.com/sivchari/gomu/pull/39
- refactor gomu by @sivchari in https://github.com/sivchari/gomu/pull/40
- Refactor by @sivchari in https://github.com/sivchari/gomu/pull/41
- refactor: overlay-based mutation and improved output handling by @sivchari in https://github.com/sivchari/gomu/pull/44
- feat: add goreleaser and tagpr configuration for v0.1.0 release by @sivchari in https://github.com/sivchari/gomu/pull/45
- fix: resolve .gomuignore and Not Viable mutation issues by @sivchari in https://github.com/sivchari/gomu/pull/46
- fix: improve mutation type safety and eliminate Not Viable mutations by @sivchari in https://github.com/sivchari/gomu/pull/47
- chore: add version.go for tagpr release management by @sivchari in https://github.com/sivchari/gomu/pull/49
