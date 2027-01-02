package ci

import (
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/report"
)

func TestFormatPRComment_NotCovered(t *testing.T) {
	summary := &report.Summary{TotalMutants: 4, KilledMutants: 2, Statistics: report.Statistics{Killed: 2, NotCovered: 2}}

	g := &GitHubIntegration{}

	if got := g.formatPRComment(summary, nil); !strings.Contains(got, "**Not covered:** 2") {
		t.Errorf("the comment does not count the mutants no test runs:\n%s", got)
	}
}
