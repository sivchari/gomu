package ci

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

var testSource = Source{
	RepoURL: "https://github.com/owner/repo",
	Commit:  testCommit,
	RunURL:  "https://github.com/owner/repo/actions/runs/42",
}

func result(status mutation.Status, file string, line int, mutatorType, id, change string) mutation.Result {
	return mutation.Result{
		Status: status,
		Change: change,
		Mutant: mutation.Mutant{ID: id, FilePath: file, Line: line, Type: mutatorType},
	}
}

func survived(file string, line int, mutatorType, id string) mutation.Result {
	return result(mutation.StatusSurvived, file, line, mutatorType, id, "changed.")
}

func notCovered(file string, line int) mutation.Result {
	return result(mutation.StatusNotCovered, file, line, "conditional_binary", "n", "changed.")
}

func TestRankOf_Order(t *testing.T) {
	t.Parallel()

	ranks := [][]string{
		{"conditional_binary", "logical_binary", "logical_not_removal", "branch_condition", "loop_condition"},
		{"error_nilify", "return_bool_literal", "return_zero_value"},
		{
			"statement_removal", "expression_removal", "assignment_removal", "remove_self_assignments",
			"empty_block", "switch_case_body_removal", "break_continue",
		},
		{"arithmetic_binary", "arithmetic_assign", "arithmetic_incdec", "invert_negatives", "bitwise_binary", "bitwise_assign", "boundary_value", "unknown"},
		{"string_literal"},
	}

	for want, types := range ranks {
		for _, mutatorType := range types {
			if got := rankOf(mutatorType); got != want {
				t.Errorf("rankOf(%q) = %d, want %d", mutatorType, got, want)
			}
		}
	}
}

func TestCollectUndetected_Order(t *testing.T) {
	t.Parallel()

	column := func(r mutation.Result, c int) mutation.Result {
		r.Mutant.Column = c

		return r
	}

	u := collectUndetected([]mutation.Result{
		survived("a.go", 1, "string_literal", "string"),
		survived("b.go", 1, "conditional_binary", "other-file"),
		survived("a.go", 9, "conditional_binary", "later-line"),
		column(survived("a.go", 2, "conditional_binary", "later-column"), 7),
		column(survived("a.go", 2, "conditional_binary", "z"), 3),
		column(survived("a.go", 2, "conditional_binary", "y"), 3),
		result(mutation.StatusKilled, "a.go", 1, "conditional_binary", "killed", ""),
		result(mutation.StatusTimedOut, "a.go", 1, "conditional_binary", "timed-out", ""),
		notCovered("d.go", 5),
		notCovered("c.go", 8),
		notCovered("c.go", 3),
		notCovered("c.go", 8),
	})

	ids := make([]string, 0, len(u.survived))
	for _, r := range u.survived {
		ids = append(ids, r.Mutant.ID)
	}

	want := []string{"y", "z", "later-column", "later-line", "other-file", "string"}
	if !slices.Equal(ids, want) {
		t.Errorf("survivors = %v, want %v", ids, want)
	}

	if u.perFile["a.go"] != 5 || u.perFile["b.go"] != 1 {
		t.Errorf("perFile = %v", u.perFile)
	}

	if u.uncoveredMutants != 4 || len(u.uncovered) != 2 {
		t.Fatalf("uncovered = %+v (%d mutants)", u.uncovered, u.uncoveredMutants)
	}

	if c := u.uncovered[0]; c.file != "c.go" || c.mutants != 3 || !slices.Equal(c.lines, []int{3, 8}) {
		t.Errorf("uncovered[0] = %+v", c)
	}
}

// sampleResults is a run with every kind of line the list can have.
func sampleResults() []mutation.Result {
	results := []mutation.Result{
		result(mutation.StatusSurvived, "internal/ci/github.go", 120, "string_literal", "0a1b2c3d4e5f",
			"`\"token \"` became `\"\"`."),
		result(mutation.StatusSurvived, "internal/ci/github.go", 88, "conditional_binary", "1b2c3d4e5f60",
			"`len(comments) < commentsPerPage` became `len(comments) <= commentsPerPage`."),
		result(mutation.StatusSurvived, "internal/report/part.go", 14, "error_nilify", "2c3d4e5f6071",
			"returns `nil` instead of the error `err`."),
		result(mutation.StatusKilled, "internal/report/part.go", 20, "conditional_binary", "killed", ""),
	}

	for _, line := range []int{40, 41, 42, 55} {
		results = append(results, notCovered("internal/ci/github.go", line))
	}

	return results
}

func TestUndetected_Section_Golden(t *testing.T) {
	t.Parallel()

	got := collectUndetected(sampleResults()).section(testSource, maxCommentBytes)

	assertGolden(t, "testdata/pr_comment/undetected.golden", []byte(got))
}

func TestUndetected_Section_NothingUndetected(t *testing.T) {
	t.Parallel()

	u := collectUndetected([]mutation.Result{result(mutation.StatusKilled, "a.go", 1, "string_literal", "k", "")})
	if got := u.section(testSource, maxCommentBytes); got != "" {
		t.Errorf("section() = %q, want nothing", got)
	}
}

func TestUndetected_Section_OnlyOneKind(t *testing.T) {
	t.Parallel()

	onlySurvived := collectUndetected([]mutation.Result{survived("a.go", 1, "string_literal", "s")}).section(Source{}, maxCommentBytes)
	for _, unwanted := range []string{"not covered", "Not covered", "Left out", "](", "this run"} {
		if strings.Contains(onlySurvived, unwanted) {
			t.Errorf("section of one survivor without a source has %q:\n%s", unwanted, onlySurvived)
		}
	}

	for _, want := range []string{"Not detected: 1 mutant\n", "1 survived (the tests", "- L1 changed. `s`\n", "`mutation-report.json` of the run"} {
		if !strings.Contains(onlySurvived, want) {
			t.Errorf("section misses %q:\n%s", want, onlySurvived)
		}
	}

	onlyUncovered := collectUndetected([]mutation.Result{notCovered("a.go", 1)}).section(testSource, maxCommentBytes)
	if strings.Contains(onlyUncovered, "survived (") || !strings.Contains(onlyUncovered, "Not covered: 1 mutant in 1 file") ||
		!strings.Contains(onlyUncovered, "1 not covered (no test") {
		t.Errorf("section of one mutant not covered:\n%s", onlyUncovered)
	}

	withoutID := collectUndetected([]mutation.Result{survived("a.go", 1, "string_literal", "")}).section(Source{}, maxCommentBytes)
	if !strings.Contains(withoutID, "- L1 changed.\n") {
		t.Errorf("a result without an ID must not show an empty one:\n%s", withoutID)
	}

	// The consecutive lines end the list, and the lines are in two files.
	two := collectUndetected([]mutation.Result{notCovered("a.go", 1), notCovered("a.go", 2), notCovered("b.go", 4)}).
		section(Source{}, maxCommentBytes)
	for _, want := range []string{"in 2 files", "`a.go`: L1-L2 (2 mutants)\n", "`b.go`: L4 (1 mutant)\n"} {
		if !strings.Contains(two, want) {
			t.Errorf("section misses %q:\n%s", want, two)
		}
	}
}

func TestUndetected_Section_Unfolded(t *testing.T) {
	t.Parallel()

	for count, want := range map[int]bool{openSurvivors: true, openSurvivors + 1: false} {
		var results []mutation.Result
		for i := range count {
			results = append(results, survived("a.go", i+1, "string_literal", "s"))
		}

		got := collectUndetected(results).section(testSource, maxCommentBytes)
		tag := map[bool]string{true: "<details open>\n", false: "<details>\n"}[want]

		if !strings.Contains(got, tag) {
			t.Errorf("%d survivors: no %q in:\n%s", count, tag, got)
		}
	}
}

func TestUndetected_Section_Budget(t *testing.T) {
	t.Parallel()

	const items = 10 // 8 survivors and 2 files not covered

	results := make([]mutation.Result, 0, items+1)

	for i := range 4 {
		results = append(results,
			survived("strings.go", i+1, "string_literal", fmt.Sprintf("string%d", i)),
			survived("conditions.go", i+1, "conditional_binary", fmt.Sprintf("condition%d", i)))
	}

	results = append(results, notCovered("x.go", 1), notCovered("x.go", 2), notCovered("y.go", 1))

	u := collectUndetected(results)

	full := u.render(testSource, items)
	if got := u.section(testSource, len(full)); got != full {
		t.Errorf("a budget of the whole section cuts it:\n%s", got)
	}

	if strings.Contains(full, "Left out") {
		t.Errorf("nothing is left out of the whole section:\n%s", full)
	}

	// The last item replaces the note on what is left out, and may be shorter.
	for n := range items {
		exact := u.render(testSource, n)
		if got := u.section(testSource, len(exact)); got != exact {
			t.Errorf("with room for exactly %d items, got:\n%s", n, got)
		}
	}

	if seven := u.render(testSource, 7); !strings.Contains(seven, "1 survived and 3 not covered.") {
		t.Errorf("seven items leave one survivor out:\n%s", seven)
	}

	for n := range items - 1 {
		want := u.render(testSource, n)

		if got := u.section(testSource, len(u.render(testSource, n+1))-1); got != want {
			t.Errorf("with room for just under %d items, got:\n%s\nwant %d items", n+1, got, n)
		}
	}

	if got := u.section(testSource, len(full)-1); !strings.Contains(got, "**Left out to fit in a comment:**") {
		t.Errorf("one byte too little must leave something out:\n%s", got)
	}

	if got, want := u.section(testSource, 0), u.render(testSource, 0); got != want {
		t.Errorf("without room, section() = %q, want the heading alone", got)
	}

	three := u.render(testSource, 3)
	for _, want := range []string{
		"**Left out to fit in a comment:** 5 survived and 3 not covered.",
		"<code>conditions.go</code>: 3 of 4 survived",
		"`condition2`",
		"`mutation-report.json` in the artifacts of [this run](https://github.com/owner/repo/actions/runs/42)",
	} {
		if !strings.Contains(three, want) {
			t.Errorf("three items miss %q:\n%s", want, three)
		}
	}

	if strings.Contains(three, "string") && strings.Contains(three, "`string0`") {
		t.Errorf("strings must be left out before conditions:\n%s", three)
	}

	nine := u.render(testSource, 9)
	if !strings.Contains(nine, "**Left out to fit in a comment:** 1 not covered.") || !strings.Contains(nine, "(2 mutants)") {
		t.Errorf("nine items list every survivor and the first file not covered:\n%s", nine)
	}

	if strings.Index(nine, "conditions.go") > strings.Index(nine, "strings.go") {
		t.Errorf("the file with the conditions must come first:\n%s", nine)
	}
}

func TestUndetected_Section_ManyRanges(t *testing.T) {
	t.Parallel()

	for places, want := range map[int]string{maxRanges: "", maxRanges + 1: " and 1 more", maxRanges + 2: " and 2 more"} {
		var results []mutation.Result
		for i := range places {
			results = append(results, notCovered("a.go", 2*i+1))
		}

		got := collectUndetected(results).section(Source{}, maxCommentBytes)
		if strings.Contains(got, "more") != (want != "") || !strings.Contains(got, want) {
			t.Errorf("%d places:\n%s", places, got)
		}

		if !strings.Contains(got, fmt.Sprintf("L%d", 2*maxRanges-1)) || strings.Contains(got, fmt.Sprintf("L%d", 2*maxRanges+1)) {
			t.Errorf("%d places: the first %d must be listed:\n%s", places, maxRanges, got)
		}
	}
}

func TestChangeText_Fallback(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("é", maxChangeText)

	tests := []struct {
		name, original, want string
	}{
		{name: "at the limit", original: long, want: "`" + long + "` became `b`."},
		{name: "over the limit", original: long + "x", want: "`" + long + "...` became `b`."},
		{name: "several lines", original: "{\n\tf()\n}", want: "`{ f() }` became `b`."},
		{name: "markdown", original: "`@x`", want: "`` `@x` `` became `b`."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := mutation.Result{Mutant: mutation.Mutant{Original: tt.original, Mutated: "b"}}
			if got := changeText(r); got != tt.want {
				t.Errorf("changeText() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFormatPRComment_Undetected(t *testing.T) {
	t.Parallel()

	github := NewGitHubIntegration("token", "owner/repo", 1)
	github.SetSource(testSource)

	summary := &report.Summary{
		Results:    sampleResults(),
		Files:      report.FileReports(sampleResults()),
		Statistics: report.Statistics{Killed: 1, Survived: 3, NotCovered: 4},
	}

	got := github.formatPRComment(summary, &QualityGateResult{Pass: false, Reason: "too low"})

	order := []string{
		"**Failure Reason:** too low",
		"**Survived:** 3",
		"### Not detected: 7 mutants",
		"/blob/" + testCommit + "/internal/ci/github.go#L88",
		"### Files with Mutations",
		"| internal/ci/github.go | 0.0% | 6 | 0 | 0 | 0 | 0 | 2 | 4 |",
		"*Generated by gomu mutation testing*",
	}

	last := -1

	for _, want := range order {
		at := strings.Index(got, want)
		if at <= last {
			t.Fatalf("%q is missing or out of order in:\n%s", want, got)
		}

		last = at
	}

	passed := github.formatPRComment(&report.Summary{}, &QualityGateResult{Pass: true, Reason: "fine"})
	for _, unwanted := range []string{"Failure Reason", "**Survived:**", "Not detected"} {
		if strings.Contains(passed, unwanted) {
			t.Errorf("a passing run without results has %q:\n%s", unwanted, passed)
		}
	}
}

func TestFormatPRComment_OneSurvivor(t *testing.T) {
	t.Parallel()

	summary := &report.Summary{Statistics: report.Statistics{Survived: 1}}

	got := NewGitHubIntegration("token", "owner/repo", 1).formatPRComment(summary, nil)
	if !strings.Contains(got, "**Survived:** 1\n") {
		t.Errorf("one survivor is not counted:\n%s", got)
	}
}

func TestFormatPRComment_FitsGitHubLimit(t *testing.T) {
	t.Parallel()

	var results []mutation.Result

	for file := range 300 {
		path := fmt.Sprintf("internal/some/rather/long/package/name/file_number_%03d.go", file)
		for line := range 20 {
			results = append(results, survived(path, line+1, "conditional_binary", "0123456789ab"), notCovered(path, 100+2*line))
		}
	}

	github := NewGitHubIntegration("token", "owner/repo", 1)
	github.SetSource(testSource)

	got := github.formatPRComment(&report.Summary{Results: results, Files: report.FileReports(results)}, nil)

	if len(got) > maxCommentBytes || len(got) < maxCommentBytes-1000 {
		t.Errorf("comment has %d bytes, want just under %d", len(got), maxCommentBytes)
	}

	if !strings.HasSuffix(got, "*Generated by gomu mutation testing*") || !strings.Contains(got, "Left out to fit") {
		t.Error("the end of the comment or the note on what is left out is missing")
	}
}

func TestFilesTable_Limits(t *testing.T) {
	t.Parallel()

	files := func(n int) []*report.FileReport {
		var list []*report.FileReport
		for i := range n {
			list = append(list, &report.FileReport{FilePath: fmt.Sprintf("f%02d.go", i), TotalMutants: 100, Survived: i})
		}

		return list
	}

	if got := filesTable(files(foldedRows)); strings.Contains(got, "details>") {
		t.Errorf("%d rows must not be folded:\n%s", foldedRows, got)
	}

	if got := filesTable(files(foldedRows + 1)); !strings.Contains(got, "<details>") || !strings.Contains(got, "</details>") {
		t.Errorf("%d rows must be folded:\n%s", foldedRows+1, got)
	}

	if got := filesTable(files(maxRows)); strings.Contains(got, "not in the table") || !strings.Contains(got, "| f00.go |") {
		t.Errorf("%d rows must all be in the table:\n%s", maxRows, got)
	}

	got := filesTable(files(maxRows + 1))
	if !strings.Contains(got, "The 1 files with the fewest undetected mutants are not in the table.") || strings.Contains(got, "| f00.go |") {
		t.Errorf("the file with the fewest survivors must be left out:\n%s", got)
	}

	if strings.Index(got, "| f01.go |") > strings.Index(got, "| f50.go |") {
		t.Errorf("rows must stay in the order of the paths:\n%s", got)
	}

	notCoveredCounts := files(maxRows + 1)
	notCoveredCounts[0].NotCovered = 1000

	if got := filesTable(notCoveredCounts); !strings.Contains(got, "| f00.go |") || strings.Contains(got, "| f01.go |") {
		t.Errorf("mutants not covered count as undetected:\n%s", got)
	}

	onlyNotCovered := files(maxRows + 1)
	for _, f := range onlyNotCovered {
		f.Survived, f.NotCovered = 0, f.Survived
	}

	if got := filesTable(onlyNotCovered); strings.Contains(got, "| f00.go |") || !strings.Contains(got, "| f01.go |") {
		t.Errorf("the file with the fewest mutants not covered must be left out:\n%s", got)
	}

	if got := filesTable([]*report.FileReport{{FilePath: "ignored.go"}}); got != "No files analyzed.\n\n" {
		t.Errorf("filesTable() = %q", got)
	}
}

func TestTableCell_Escapes(t *testing.T) {
	t.Parallel()

	for path, want := range map[string]string{
		"internal/a_b-c.go": "internal/a_b-c.go",
		"a|b.go":            "`a\\|b.go`",
		"<i>@me.go":         "`<i>@me.go`",
	} {
		if got := tableCell(path); got != want {
			t.Errorf("tableCell(%q) = %q, want %q", path, got, want)
		}
	}
}
