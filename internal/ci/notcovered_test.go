package ci

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/report"
)

func TestWriteConsoleReport_NotCovered(t *testing.T) {
	summary := &report.Summary{TotalMutants: 4, KilledMutants: 2, Statistics: report.Statistics{Killed: 2, NotCovered: 2}}

	var out bytes.Buffer

	writeConsoleReport(&out, summary, nil)

	if !strings.Contains(out.String(), "Not covered: 2\n") {
		t.Errorf("the console report does not count the mutants no test runs:\n%s", out.String())
	}

	summary.Statistics.NotCovered = 0

	out.Reset()

	writeConsoleReport(&out, summary, nil)

	if strings.Contains(out.String(), "Not covered") {
		t.Errorf("a run without any mentions them:\n%s", out.String())
	}
}

func TestFormatPRComment_NotCovered(t *testing.T) {
	summary := &report.Summary{TotalMutants: 4, KilledMutants: 2, Statistics: report.Statistics{Killed: 2, NotCovered: 2}}

	g := &GitHubIntegration{}

	if got := g.formatPRComment(summary, nil); !strings.Contains(got, "**Not covered:** 2") {
		t.Errorf("the comment does not count the mutants no test runs:\n%s", got)
	}
}
