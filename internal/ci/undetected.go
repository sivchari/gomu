package ci

import (
	"cmp"
	"fmt"
	"html"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

const (
	// openSurvivors is the number of survivors up to which their lists are
	// shown unfolded.
	openSurvivors = 10
	// maxRanges is how many ranges of lines no test runs are listed for a file.
	maxRanges = 20
	// maxChangeText is the length at which source text is cut for a result
	// that does not say what its mutant does.
	maxChangeText = 40
)

// rankOf orders survivors by how likely the missing test guards against a real
// bug: a wrong condition takes another path, a wrong result or a lost error
// reaches the caller, removed code loses an effect, a wrong value is often off
// by one, and a changed string is mostly a message that no test means to check.
func rankOf(mutatorType string) int {
	switch mutatorType {
	case "conditional_binary", "logical_binary", "logical_not_removal", "branch_condition", "loop_condition":
		return 0
	case "error_nilify", "return_bool_literal", "return_zero_value":
		return 1
	case "statement_removal", "expression_removal", "assignment_removal", "remove_self_assignments",
		"empty_block", "switch_case_body_removal", "break_continue":
		return 2
	case "string_literal":
		return 4
	default:
		return 3
	}
}

// uncovered is the mutants of one file that no test runs.
type uncovered struct {
	file    string // path of the results
	lines   []int
	mutants int
}

// undetected is the mutants that the tests did not catch.
type undetected struct {
	// survived is ordered with the most useful first.
	survived []mutation.Result
	// perFile is the number of survived mutants of each file.
	perFile          map[string]int
	uncovered        []uncovered
	uncoveredMutants int
}

func collectUndetected(results []mutation.Result) undetected {
	u := undetected{perFile: make(map[string]int)}
	lines := make(map[string][]int)

	for _, r := range results {
		switch r.Status {
		case mutation.StatusSurvived:
			u.survived = append(u.survived, r)
			u.perFile[r.Mutant.FilePath]++
		case mutation.StatusNotCovered:
			lines[r.Mutant.FilePath] = append(lines[r.Mutant.FilePath], r.Mutant.Line)
			u.uncoveredMutants++
		}
	}

	slices.SortFunc(u.survived, func(a, b mutation.Result) int {
		return cmp.Or(
			cmp.Compare(rankOf(a.Mutant.Type), rankOf(b.Mutant.Type)),
			strings.Compare(a.Mutant.FilePath, b.Mutant.FilePath),
			cmp.Compare(a.Mutant.Line, b.Mutant.Line),
			cmp.Compare(a.Mutant.Column, b.Mutant.Column),
			strings.Compare(a.Mutant.ID, b.Mutant.ID),
		)
	})

	for _, file := range slices.Sorted(maps.Keys(lines)) {
		all := lines[file]
		slices.Sort(all)
		u.uncovered = append(u.uncovered, uncovered{file: file, lines: slices.Compact(all), mutants: len(lines[file])})
	}

	return u
}

// section returns the list of the mutants the tests did not catch, in at most
// budget bytes where the budget holds more than its heading. It is empty when
// there are none.
func (u undetected) section(source Source, budget int) string {
	// One item is a survivor or the lines of a file that no test runs.
	items := len(u.survived) + len(u.uncovered)
	if items == 0 {
		return ""
	}

	if all := u.render(source, items); len(all) <= budget {
		return all
	}

	// The most items that fit.
	fit := sort.Search(items-1, func(n int) bool { return len(u.render(source, n+1)) > budget })

	return u.render(source, fit)
}

// render returns the section with its first n items.
func (u undetected) render(source Source, n int) string {
	var b strings.Builder

	fmt.Fprintf(&b, "### Not detected: %s\n\n", countMutants(len(u.survived)+u.uncoveredMutants))

	var counts []string
	if len(u.survived) > 0 {
		counts = append(counts, fmt.Sprintf("%d survived (the tests pass with the change)", len(u.survived)))
	}

	if u.uncoveredMutants > 0 {
		counts = append(counts, fmt.Sprintf("%d not covered (no test runs the code)", u.uncoveredMutants))
	}

	fmt.Fprintf(&b, "%s. Survivors come first: conditions, then results and errors, removed code, values, and strings last.\n\n",
		strings.Join(counts, ", "))

	shown := min(n, len(u.survived))
	u.writeSurvived(&b, source, u.survived[:shown])

	files := u.uncovered[:max(n-len(u.survived), 0)]
	listed := u.writeUncovered(&b, source, files)

	var left []string
	if rest := len(u.survived) - shown; rest > 0 {
		left = append(left, fmt.Sprintf("%d survived", rest))
	}

	if rest := u.uncoveredMutants - listed; rest > 0 {
		left = append(left, fmt.Sprintf("%d not covered", rest))
	}

	if len(left) > 0 {
		fmt.Fprintf(&b, "**Left out to fit in a comment:** %s.\n\n", strings.Join(left, " and "))
	}

	where := "of the run"
	if source.RunURL != "" {
		where = fmt.Sprintf("in the artifacts of [this run](%s)", source.RunURL)
	}

	fmt.Fprintf(&b, "Every mutant is in `mutation-report.json` %s. Locally, `gomu run` and then `gomu survivors` lists these.\n\n", where)

	return b.String()
}

// writeSurvived writes one list for each file of survivors, the file with the
// most useful of them first.
func (u undetected) writeSurvived(b *strings.Builder, source Source, survivors []mutation.Result) {
	var files []string

	byFile := make(map[string][]mutation.Result)

	for _, r := range survivors {
		path := r.Mutant.FilePath
		if _, ok := byFile[path]; !ok {
			files = append(files, path)
		}

		byFile[path] = append(byFile[path], r)
	}

	open := ""
	if len(u.survived) <= openSurvivors {
		open = " open"
	}

	for _, path := range files {
		count := fmt.Sprint(u.perFile[path])
		if len(byFile[path]) < u.perFile[path] {
			count = fmt.Sprintf("%d of %d", len(byFile[path]), u.perFile[path])
		}

		fmt.Fprintf(b, "<details%s>\n<summary><code>%s</code>: %s survived</summary>\n\n",
			open, html.EscapeString(displayPath(path)), count)

		inRepo := repoPath(path)

		for _, r := range byFile[path] {
			fmt.Fprintf(b, "- %s %s", source.lineLink(inRepo, r.Mutant.Line, r.Mutant.Line), changeText(r))

			if r.Mutant.ID != "" {
				fmt.Fprintf(b, " %s", report.CodeSpan(r.Mutant.ID))
			}

			b.WriteString("\n")
		}

		b.WriteString("\n</details>\n\n")
	}
}

// writeUncovered writes the lines that no test runs, one line for each of
// files, and returns how many mutants those lines hold.
func (u undetected) writeUncovered(b *strings.Builder, source Source, files []uncovered) int {
	if len(files) == 0 {
		return 0
	}

	fmt.Fprintf(b, "<details>\n<summary>Not covered: %s in %s</summary>\n\n",
		countMutants(u.uncoveredMutants), countFiles(len(u.uncovered)))

	listed := 0

	for _, f := range files {
		listed += f.mutants

		inRepo := repoPath(f.file)

		var ranges []string

		for i := 0; i < len(f.lines); {
			last := i
			for last+1 < len(f.lines) && f.lines[last+1] == f.lines[last]+1 {
				last++
			}

			ranges = append(ranges, source.lineLink(inRepo, f.lines[i], f.lines[last]))
			i = last + 1
		}

		more := ""
		if len(ranges) > maxRanges {
			more = fmt.Sprintf(" and %d more", len(ranges)-maxRanges)
			ranges = ranges[:maxRanges]
		}

		fmt.Fprintf(b, "- %s: %s%s (%s)\n",
			report.CodeSpan(displayPath(f.file)), strings.Join(ranges, ", "), more, countMutants(f.mutants))
	}

	b.WriteString("\n</details>\n\n")

	return listed
}

// changeText says what the mutant of r does.
func changeText(r mutation.Result) string {
	if r.Change != "" {
		return r.Change
	}

	cut := func(s string) string {
		text := []rune(strings.Join(strings.Fields(s), " "))
		if len(text) > maxChangeText {
			return string(text[:maxChangeText]) + "..."
		}

		return string(text)
	}

	return fmt.Sprintf("%s became %s.", report.CodeSpan(cut(r.Mutant.Original)), report.CodeSpan(cut(r.Mutant.Mutated)))
}

func countMutants(n int) string {
	if n == 1 {
		return "1 mutant"
	}

	return fmt.Sprintf("%d mutants", n)
}

func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}

	return fmt.Sprintf("%d files", n)
}
