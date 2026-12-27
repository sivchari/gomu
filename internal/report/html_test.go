package report

import (
	"encoding/xml"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/sivchari/gomu/internal/mutation"
)

// hostile ends the element and the attribute it is put in, unless it is
// escaped, and has bytes that are not UTF-8 in front of what has to be.
const hostile = ` </div><script>alert(1)</script><img src=x onerror=alert(2)> " ' &amp; & </style> ` +
	"\xff\xfe \xc0<b>\xe2\"'>"

// shownFields are the names of the strings of a summary that the HTML report
// shows, each of which dataSummary fills with its own value.
var shownFields = []string{
	"package", "reason", "packageOutput", "mutationType", "filesKey",
	"status", "filePath", "mutator", "type", "firstMutator", "secondMutator",
	"function", "description", "original", "mutated", "context",
	"killedBy", "coveringTest", "testStatus", "testName", "testPackage", "testOutput", "version",
}

// dataSummary returns a summary whose strings, all of which come from source
// code, file names and test output, are value of their names.
func dataSummary(value func(name string) string) *Summary {
	return &Summary{
		TotalFiles: 1, ProcessedFiles: 1, TotalMutants: 2, Version: value("version"),
		Statistics: Statistics{
			Killed: 1, Survived: 1, Score: 50,
			MutationTypes: map[string]TypeStatistics{value("mutationType"): {Total: 2, Killed: 1}},
		},
		Files:           map[string]*FileReport{value("filesKey"): {TotalMutants: 2, KilledMutants: 1, MutationScore: 50}},
		PackageFailures: []PackageFailure{{Package: value("package"), Reason: value("reason"), Output: value("packageOutput")}},
		Results: []mutation.Result{
			{
				Mutant: mutation.Mutant{
					FilePath: value("filePath"), Line: 3, Column: 4, Mutator: value("mutator"),
					Function: value("function"), Description: value("description"),
					Original: value("original"), Mutated: value("mutated"), Context: value("context"),
				},
				Status:    mutation.Status(value("status")),
				KilledBy:  value("killedBy"),
				CoveredBy: []string{value("coveringTest"), value("coveringTest")},
				TestOutput: []mutation.TestInfo{{
					Status: value("testStatus"), Name: value("testName"),
					Package: value("testPackage"), Output: value("testOutput"), Duration: 7,
				}},
				TestsFailed: 1,
			},
			{Mutant: mutation.Mutant{Type: value("type"), Mutators: []string{value("firstMutator"), value("secondMutator")}}},
		},
	}
}

// page is what a reader of an HTML document sees of its structure and text.
type page struct {
	// elements are the elements in document order, each with the names of its
	// attributes.
	elements []string
	// texts are the runs of text and the values of the attributes.
	texts []string
}

// parsePage parses the HTML report of summary. Invalid bytes are replaced
// first, as a browser replaces them.
func parsePage(t *testing.T, summary *Summary) page {
	t.Helper()

	var data []byte

	t.Run("write", func(t *testing.T) {
		t.Chdir(t.TempDir())

		g, err := New("html")
		if err != nil {
			t.Fatal(err)
		}

		if err := g.generateHTML(summary); err != nil {
			t.Fatalf("generateHTML: %v", err)
		}

		if data, err = os.ReadFile("mutation-report.html"); err != nil {
			t.Fatal(err)
		}
	})

	decoder := xml.NewDecoder(strings.NewReader(string([]rune(string(data)))))
	decoder.Strict, decoder.AutoClose, decoder.Entity = false, xml.HTMLAutoClose, xml.HTMLEntity

	var p page

	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return p
		}

		if err != nil {
			t.Fatalf("the report does not parse: %v", err)
		}

		switch token := token.(type) {
		case xml.StartElement:
			element := token.Name.Local
			for _, attr := range token.Attr {
				element += " " + attr.Name.Local
				p.texts = append(p.texts, attr.Value)
			}

			p.elements = append(p.elements, element)
		case xml.CharData:
			p.texts = append(p.texts, string(token))
		}
	}
}

func (p page) shows(s string) bool {
	return slices.ContainsFunc(p.texts, func(text string) bool { return strings.Contains(text, s) })
}

// What the report shows of the code under test is text: it adds no element and
// no attribute to the page.
func TestGenerateHTML_DataStaysText(t *testing.T) {
	plain := parsePage(t, dataSummary(func(name string) string { return name }))
	got := parsePage(t, dataSummary(func(name string) string { return name + hostile }))

	if diff := cmp.Diff(plain.elements, got.elements); diff != "" {
		t.Errorf("the data changed the elements of the page (-plain +hostile):\n%s", diff)
	}

	for _, name := range shownFields {
		if want := string([]rune(name + hostile)); !got.shows(want) {
			t.Errorf("the page does not show %s as text", name)
		}
	}
}

// Values that are part of the markup, such as the class of a status and the
// width of a bar, come out as they are.
func TestGenerateHTML_ValuesInAttributes(t *testing.T) {
	got := parsePage(t, dataSummary(func(name string) string { return name }))

	for _, want := range []string{"mutant-item status", "mutant-status status", "test-item testStatus", "test-status testStatus", "50.0", "mutator", "type"} {
		if !slices.Contains(got.texts, want) {
			t.Errorf("the page has no attribute or text %q", want)
		}
	}

	// What html/template writes in the place of a value it rejects.
	if got.shows("ZgotmplZ") {
		t.Error("a value was rejected by the template")
	}
}
