package report

import (
	"testing"
	"time"
)

func TestConsoleSummary(t *testing.T) {
	tests := []struct {
		name    string
		summary Summary
		want    string
	}{
		{
			name: "mixed",
			summary: Summary{
				ProcessedFiles: 9, TotalMutants: 414, ReusedMutants: 120, Duration: 123456 * time.Millisecond,
				Statistics: Statistics{Killed: 340, TimedOut: 3, Survived: 50, NotCovered: 12, NotViable: 7, Errors: 2, Score: 343.0 / 405 * 100},
			},
			want: `
Mutation Score: 84.7% (343 of 405 mutants detected by the tests)
  340 killed, 3 timed out, 50 survived, 12 not covered by any test
  Not scored: 7 that do not compile, 2 errors (--output=json says why)
  414 mutants in 9 files, 120 reused from earlier runs, took 2m3s
`,
		},
		{
			name: "all killed",
			summary: Summary{
				ProcessedFiles: 1, TotalMutants: 1, Duration: 1234 * time.Millisecond,
				Statistics: Statistics{Killed: 1, Score: 100},
			},
			want: `
Mutation Score: 100.0% (1 of 1 mutant detected by the tests)
  1 killed
  1 mutant in 1 file, took 1.2s
`,
		},
		{
			name:    "nothing tested",
			summary: Summary{ProcessedFiles: 1, TotalMutants: 2, Statistics: Statistics{Errors: 2}, PackageFailures: []PackageFailure{{}}},
			want: `
Mutation Score: none (nothing was tested)
  Not scored: 2 errors (--output=json says why)
  2 mutants in 1 file, took 0s
  The score leaves out 1 package(s) whose tests do not pass.
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := consoleSummary(&tt.summary); got != tt.want {
				t.Errorf("summary:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}
