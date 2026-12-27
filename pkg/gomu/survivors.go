package gomu

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/goccy/go-json/jsontext"
	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// ErrNoResults is wrapped by the error Survivors returns when the module has
// no stored results to read.
var ErrNoResults = errors.New("gomu: no results")

// Formats of the output of Survivors.
const (
	FormatText = "text"
	FormatJSON = "json"
)

// SurvivorsOptions configures Survivors.
type SurvivorsOptions struct {
	// Format is FormatText (the default) or FormatJSON.
	Format string
}

// Survivor is a mutant that the tests did not catch, as Survivors reports it
// in JSON. Where the mutant is stale only what the store knows is set.
type Survivor struct {
	// ID is the identifier to pass to gomu run --only.
	ID string `json:"id"`
	// Status is SURVIVED (the tests pass with the change) or NOT_COVERED (no
	// test runs the changed code).
	Status string `json:"status"`
	// File is relative to the module root, with slashes.
	File string `json:"file"`
	// Line and Column are where the change is in the current source; where the
	// mutant is stale, the line is the one recorded.
	Line   int `json:"line"`
	Column int `json:"column"`
	// Function is the function that holds the change, as "Name" or
	// "Recv.Name"; empty outside any function.
	Function string `json:"function"`
	Mutator  string `json:"mutator"`
	Original string `json:"original"`
	Mutated  string `json:"mutated"`
	// Before and After are the text of the changed lines of the current source
	// without and with the change, joined by newlines. They are empty where
	// the mutant is stale.
	Before string `json:"before"`
	After  string `json:"after"`
	// Removed is set when the change deletes the line: After is then empty.
	Removed bool `json:"removed"`
	// Change says in words what the mutant does.
	Change string `json:"change"`
	// Missing is the test case that would catch the mutant, derived exactly
	// for comparisons and && and ||, and otherwise what no test checks. It is
	// empty where no test runs the code, and where the mutant is stale.
	Missing string `json:"missing"`
	// CoveredBy lists the tests that run the changed code; empty if none, or
	// if the run did not record them.
	CoveredBy []string `json:"coveredBy"`
	// Stale is set when the code of the mutant is no longer in the source, so
	// that it cannot be checked until gomu run has refreshed the results.
	Stale bool `json:"stale"`
	// Command is the command that checks the mutant: gomu run --only ID, or
	// gomu run where it is stale.
	Command string `json:"command"`

	snippet *snippet
}

// snippet is the lines around a change, for the text format.
type snippet struct {
	first         int // line number of the first changed line
	before, after []string
	removed       bool
	caseBody      bool // the removed lines are the body of a case
	sameLine      bool // each of after is a change of the line first
	contextBefore *numberedLine
	contextAfter  *numberedLine
}

type numberedLine struct {
	number int
	text   string
}

// Survivors is SurvivorsPatterns with one pattern. An empty path lists every
// stored mutant of the module of the working directory.
func Survivors(w io.Writer, path string, opts *SurvivorsOptions) error {
	var patterns []string
	if path != "" {
		patterns = []string{path}
	}

	return SurvivorsPatterns(w, patterns, opts)
}

// SurvivorsPatterns writes the mutants that the last run of gomu did not catch
// (the ones that survived and the ones no test runs), read from the stored
// results of the module. It runs no tests. Patterns limit the list to the
// packages and files they name, as for gomu run; without any, everything
// stored for the module of the working directory is listed.
//
// Each mutant is shown with the line it changes, so that a test can be written
// for it without reading anything else. A mutant whose code has changed since
// it was recorded is marked stale rather than dropped.
func SurvivorsPatterns(w io.Writer, patterns []string, opts *SurvivorsOptions) error {
	format := FormatText
	if opts != nil && opts.Format != "" {
		format = opts.Format
	}

	if format != FormatText && format != FormatJSON {
		return fmt.Errorf("unknown format %q: use %q or %q", format, FormatText, FormatJSON)
	}

	scope, err := analysis.ResolveScope(patterns, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to resolve the target: %w", err)
	}

	root := scope.Root()
	storePath := filepath.Join(root, results.Dir, results.FileName)

	store, err := results.Open(storePath)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", storePath, err)
	}

	if len(store.Entries()) == 0 {
		return fmt.Errorf("%w: %s has none; run `gomu run` first to record them", ErrNoResults, results.Relative(root, storePath))
	}

	entries := store.Entries()
	if len(patterns) > 0 {
		entries = slices.DeleteFunc(entries, func(e results.Entry) bool {
			return !scope.Contains(filepath.Join(root, filepath.FromSlash(e.File)))
		})
	}

	survivors, err := listSurvivors(root, entries, store.AllMutants())
	if err != nil {
		return err
	}

	suffix := moduleSuffix(root)

	for i := range survivors {
		s := &survivors[i]

		s.Command = "gomu run"
		switch {
		case !s.Stale:
			// --only takes the mutant set from the results.
			s.Command += " --only " + s.ID + suffix
		default:
			if store.AllMutants() {
				s.Command += " --all-mutants"
			}

			// A run of the whole module needs a pattern when it is named from
			// outside.
			if suffix != "" {
				s.Command += suffix + "/..."
			}
		}
	}

	if format == FormatJSON {
		return writeSurvivorsJSON(w, survivors)
	}

	return writeSurvivorsText(w, survivors)
}

// moduleSuffix is what a command that works on the module must end with to
// find it: nothing when the caller is inside the module, else its path.
func moduleSuffix(root string) string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}

	if rel, err := filepath.Rel(root, wd); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}

	return " " + root
}

// listSurvivors returns the entries that were not caught, each with the change
// it makes in the current source. allMutants is the mutant set of the last run;
// entries of the other set are left out.
func listSurvivors(root string, entries []results.Entry, allMutants bool) ([]Survivor, error) {
	byFile := make(map[string][]results.Entry)

	var files []string

	for _, e := range entries {
		if e.Status != mutation.StatusSurvived && e.Status != mutation.StatusNotCovered {
			continue
		}

		if _, ok := byFile[e.File]; !ok {
			files = append(files, e.File)
		}

		byFile[e.File] = append(byFile[e.File], e)
	}

	var (
		survivors []Survivor
		generator *survivorGenerator
	)

	for _, file := range files {
		if generator == nil {
			g, err := newSurvivorGenerator(root, allMutants)
			if err != nil {
				return nil, err
			}

			generator = g
		}

		survivors = append(survivors, generator.describe(file, byFile[file])...)
	}

	slices.SortFunc(survivors, func(a, b Survivor) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), strings.Compare(a.ID, b.ID))
	})

	return survivors, nil
}

// survivorGenerator regenerates the mutants of the current source, the way a
// run generates them, to find out where each stored mutant is now.
type survivorGenerator struct {
	root       string
	engine     *mutation.Engine
	allMutants bool
}

func newSurvivorGenerator(root string, allMutants bool) (*survivorGenerator, error) {
	engine, err := mutation.New()
	if err != nil {
		return nil, fmt.Errorf("failed to create mutator: %w", err)
	}

	engine.SetRoot(root)

	// The IDs of a run follow from the mutants that type analysis lets
	// through, so the analysis must see the same packages.
	bc, err := analysis.LoadBuildContext(root, nil, os.Environ())
	if err != nil {
		return nil, fmt.Errorf("failed to load build configuration: %w", err)
	}

	engine.SetBuildContext(bc)

	return &survivorGenerator{root: root, engine: engine, allMutants: allMutants}, nil
}

// generate returns the mutants of one mutant set of the file at path, by ID,
// and the IDs of those left out of it on purpose.
func (g *survivorGenerator) generate(path string, allMutants bool) (byID map[string]mutation.Mutant, leftOut map[string]bool) {
	g.engine.SetAllMutants(allMutants)

	byID, leftOut = make(map[string]mutation.Mutant), make(map[string]bool)

	generation, err := g.engine.Generate(path)
	if err != nil {
		return byID, leftOut
	}

	for _, m := range generation.Mutants {
		byID[m.ID] = m
	}

	for _, m := range append(generation.Skipped, generation.Ignored...) {
		leftOut[m.ID] = true
	}

	return byID, leftOut
}

// describe returns the survivors for the entries of one file.
func (g *survivorGenerator) describe(file string, entries []results.Entry) []Survivor {
	abs := filepath.Join(g.root, filepath.FromSlash(file))

	var (
		current, other map[string]mutation.Mutant
		leftOut        map[string]bool
	)

	src, readErr := os.ReadFile(abs)
	if readErr == nil {
		current, leftOut = g.generate(abs, g.allMutants)
	}

	reader := newSourceReader(src)
	survivors := make([]Survivor, 0, len(entries))

	for _, e := range entries {
		s := Survivor{
			ID:        e.ID,
			Status:    string(e.Status),
			File:      e.File,
			Line:      e.Line,
			Function:  e.Function,
			Mutator:   e.Mutator,
			Original:  e.Original,
			Mutated:   e.Mutated,
			CoveredBy: append([]string{}, e.CoveredBy...),
		}

		// A //gomu:ignore comment or a skip rule has silenced it since.
		if leftOut[e.ID] {
			continue
		}

		m, ok := current[e.ID]
		if !ok && readErr == nil && e.MinimalSet == g.allMutants {
			// An earlier run of the other set left the entry. A mutant of only
			// that set, of code that has not changed, is not what the last run
			// asks about.
			if other == nil {
				other, _ = g.generate(abs, !g.allMutants)
			}

			if _, found := other[e.ID]; found {
				continue
			}
		}

		if !ok {
			s.Stale = true
			survivors = append(survivors, s)

			continue
		}

		s.Line, s.Column, s.Function = m.Line, m.Column, m.Function
		s.fillChange(reader, abs, m)

		survivors = append(survivors, s)
	}

	return survivors
}

// fillChange sets what the mutant changes in the file at abs, which reader has
// read. A mutant that cannot be applied keeps no lines, and the text format
// falls back to Original and Mutated.
func (s *Survivor) fillChange(reader *sourceReader, abs string, m mutation.Mutant) {
	src := reader.src
	h := hintFor(reader, m, m.Function)
	s.Change = h.change

	if s.Status != string(mutation.StatusNotCovered) {
		s.Missing = h.missing
	}

	mutated, err := mutation.ApplyMutantToSourceKeepingLines(src, abs, m)
	if err != nil {
		return
	}

	first, before, after := changedLines(src, mutated)
	if first == 0 {
		return
	}

	removed := isRemoval(before, after)

	s.Before, s.After, s.Removed = strings.Join(before, "\n"), strings.Join(after, "\n"), removed
	if removed {
		s.After = ""
	}

	lines := strings.Split(string(src), "\n")
	sn := &snippet{first: first, before: before, after: after, removed: removed, caseBody: m.Type == typeSwitchCaseBody}

	if first > 1 {
		sn.contextBefore = &numberedLine{first - 1, lines[first-2]}
	}

	if next := first + len(before); next <= len(lines) && (next < len(lines) || lines[next-1] != "") {
		sn.contextAfter = &numberedLine{next, lines[next-1]}
	}

	s.snippet = sn
}

// lineDirective is the comment the line-preserving apply leaves after a change
// that adds or removes lines.
var lineDirective = regexp.MustCompile(`/\*line :\d+:\d+\*/`)

// changedLines returns the lines that differ between original and mutated: the
// number of the first one, and the lines of each text. first is 0 when the
// texts are the same.
func changedLines(original, mutated []byte) (first int, before, after []string) {
	if len(lineDirective.FindAll(mutated, -1)) > len(lineDirective.FindAll(original, -1)) {
		mutated = lineDirective.ReplaceAll(mutated, nil)
	}

	if bytes.Equal(original, mutated) {
		return 0, nil, nil
	}

	o, m := strings.Split(string(original), "\n"), strings.Split(string(mutated), "\n")

	// Lines are compared without their indentation: the printer that writes a
	// changed block does not indent the line that closes it.
	same := func(a, b string) bool { return strings.TrimSpace(a) == strings.TrimSpace(b) }

	prefix := 0
	for prefix < len(o) && prefix < len(m) && same(o[prefix], m[prefix]) {
		prefix++
	}

	suffix := 0
	for suffix < len(o)-prefix && suffix < len(m)-prefix && same(o[len(o)-1-suffix], m[len(m)-1-suffix]) {
		suffix++
	}

	return prefix + 1, o[prefix : len(o)-suffix], m[prefix : len(m)-suffix]
}

// isRemoval reports whether a change leaves nothing but blank lines where
// there was code: the mutant deletes the line.
func isRemoval(before, after []string) bool {
	blank := func(lines []string) bool {
		return !slices.ContainsFunc(lines, func(l string) bool { return strings.TrimSpace(l) != "" })
	}

	return !blank(before) && blank(after)
}

func writeSurvivorsJSON(w io.Writer, survivors []Survivor) error {
	if survivors == nil {
		survivors = []Survivor{}
	}

	// The text of the source is shown as it is, and an encoder ends the
	// document with a newline.
	enc := jsontext.NewEncoder(w, jsonopt.Write, jsontext.EscapeForHTML(false), jsontext.WithIndent("  "))

	if err := json.MarshalEncode(enc, survivors); err != nil {
		return fmt.Errorf("failed to write survivors: %w", err)
	}

	return nil
}

func writeSurvivorsText(w io.Writer, survivors []Survivor) error {
	var b strings.Builder

	if len(survivors) == 0 {
		b.WriteString("No mutants survived.\n")
	} else {
		writeHeader(&b, survivors)

		for _, group := range joinSame(survivors) {
			b.WriteString("\n")
			writeBlock(&b, group)
		}
	}

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("failed to write survivors: %w", err)
	}

	return nil
}

// writeHeader writes the instructions that open the text format.
func writeHeader(b *strings.Builder, survivors []Survivor) {
	var survived, notCovered, stale int

	for _, s := range survivors {
		if s.Status == string(mutation.StatusNotCovered) {
			notCovered++
		} else {
			survived++
		}

		if s.Stale {
			stale++
		}
	}

	var counts []string

	if survived > 0 {
		counts = append(counts, fmt.Sprintf("%s survived: the tests still pass when the code is changed as shown.", mutants(survived)))
	}

	if notCovered > 0 {
		verb := "are"
		if notCovered == 1 {
			verb = "is"
		}

		counts = append(counts, fmt.Sprintf("%s %s in code no test runs.", mutants(notCovered), verb))
	}

	b.WriteString(strings.Join(counts, " ") + "\n")

	if len(survivors) == 1 {
		b.WriteString("Add or extend a test that fails with the change and passes without it.\n")
		b.WriteString("Do not change the code under test. Check the mutant with the command shown.\n")
	} else {
		b.WriteString("For each one, add or extend a test that fails with the change and passes without it.\n")
		b.WriteString("Do not change the code under test. Check a mutant with the command shown.\n")
	}

	switch stale {
	case 0:
	case 1:
		b.WriteString("1 of them is stale: the code changed after gomu recorded it; `gomu run` refreshes it.\n")
	default:
		fmt.Fprintf(b, "%d of them are stale: the code changed after gomu recorded them; `gomu run` refreshes them.\n", stale)
	}
}

// mutants returns "1 mutant" or "N mutants".
func mutants(n int) string {
	if n == 1 {
		return "1 mutant"
	}

	return fmt.Sprintf("%d mutants", n)
}

// joinSame groups the survivors that change the same code and that the same
// test would catch, such as a constant made one larger and one smaller, in the
// order of their first.
func joinSame(survivors []Survivor) [][]Survivor {
	type place struct {
		file, original, mutator, status, missing string
		line, column                             int
	}

	groups := make([][]Survivor, 0, len(survivors))

	at := make(map[place]int)

	for _, s := range survivors {
		key := place{s.File, s.Original, s.Mutator, s.Status, s.Missing, s.Line, s.Column}

		if i, ok := at[key]; ok && !s.Stale {
			groups[i] = append(groups[i], s)

			continue
		}

		if !s.Stale {
			at[key] = len(groups)
		}

		groups = append(groups, []Survivor{s})
	}

	return groups
}

// writeBlock writes the block of the mutants of one group (see joinSame).
func writeBlock(b *strings.Builder, group []Survivor) {
	s := group[0]

	ids := make([]string, len(group))
	for i, m := range group {
		ids[i] = m.ID
	}

	fmt.Fprintf(b, "%s  %s:%d", strings.Join(ids, ", "), s.File, s.Line)

	if s.Function != "" {
		b.WriteString("  " + s.Function)
	}

	b.WriteString("  " + s.Mutator)

	if s.Stale {
		b.WriteString("  [stale]\n")
		b.WriteString("  The code changed after this result was recorded. Run `gomu run` to refresh it.\n")

		return
	}

	b.WriteString("\n")

	if s.snippet != nil {
		writeSnippet(b, joinedSnippet(group))
	}

	for _, m := range group {
		fmt.Fprintf(b, "  Change: %s\n", m.Change)
	}

	if s.Missing != "" {
		fmt.Fprintf(b, "  Missing: %s\n", s.Missing)
	}

	switch {
	case s.Status == string(mutation.StatusNotCovered) && s.Function != "":
		fmt.Fprintf(b, "  No test runs this line: add a test that calls %s.\n", s.Function)
	case s.Status == string(mutation.StatusNotCovered):
		b.WriteString("  No test runs this line: add a test that runs this code.\n")
	case len(s.CoveredBy) > 0:
		fmt.Fprintf(b, "  Tests that run this line: %s\n", strings.Join(s.CoveredBy, ", "))
	}

	// --only takes all IDs at once; a module named after the ID stays last.
	command := s.Command
	if len(ids) > 1 {
		command = strings.Replace(command, s.ID, strings.Join(ids, ","), 1)
	}

	fmt.Fprintf(b, "  Check: %s\n", command)
}

// joinedSnippet is the lines of the first mutant of a group with the changed
// lines of the others, where all change one line into another.
func joinedSnippet(group []Survivor) *snippet {
	joined := *group[0].snippet

	for _, s := range group[1:] {
		sn := s.snippet
		if sn == nil || sn.removed || joined.removed || len(sn.before) != 1 || len(sn.after) != 1 {
			return group[0].snippet
		}

		joined.after = append(slices.Clip(joined.after), sn.after...)
		joined.sameLine = true
	}

	return &joined
}

// maxSnippetLines is how many removed lines the text format shows.
const maxSnippetLines = 8

// writeSnippet writes the lines around a change, the original ones marked "-"
// and the changed ones "+".
func writeSnippet(b *strings.Builder, sn *snippet) {
	last := sn.first + max(len(sn.before), len(sn.after)) - 1
	if sn.sameLine {
		last = sn.first
	}

	if sn.contextAfter != nil {
		last = max(last, sn.contextAfter.number)
	}

	width := len(fmt.Sprint(last))

	line := func(marker string, number int, text string) {
		text = strings.TrimRight(text, " \t\r")
		prefix := fmt.Sprintf("  %s %*d |", marker, width, number)

		if text == "" {
			b.WriteString(prefix + "\n")

			return
		}

		b.WriteString(prefix + " " + text + "\n")
	}

	if c := sn.contextBefore; c != nil {
		line(" ", c.number, c.text)
	}

	for i, text := range sn.before {
		if i == maxSnippetLines {
			gutter := fmt.Sprintf("  %s %*s |", "-", width, "")
			fmt.Fprintf(b, "%s ... (%d more lines)\n", gutter, len(sn.before)-maxSnippetLines)

			break
		}

		line("-", sn.first+i, text)
	}

	if sn.removed {
		marker := "(line removed)"

		switch {
		case sn.caseBody:
			marker = "(case body removed)"
		case len(sn.before) > 1:
			marker = "(lines removed)"
		}

		// The marker takes the indentation of the line it stands for.
		first := sn.before[0]
		indent := first[:len(first)-len(strings.TrimLeft(first, " \t"))]

		line("+", sn.first, indent+marker)
	} else {
		for i, text := range sn.after {
			number := sn.first + i
			if sn.sameLine {
				number = sn.first
			}

			line("+", number, text)
		}
	}

	if c := sn.contextAfter; c != nil {
		line(" ", c.number, c.text)
	}
}
