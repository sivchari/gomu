package ci

import (
	"fmt"

	"github.com/sivchari/gomu/internal/report"
)

// QualityGateResult represents the result of quality gate evaluation.
type QualityGateResult struct {
	Pass          bool    `json:"pass"`
	MutationScore float64 `json:"mutationScore"`
	Reason        string  `json:"reason"`
	// NoScore is set when nothing was tested, so that MutationScore is not a
	// score of the tests.
	NoScore bool `json:"noScore,omitempty"`
}

// QualityGateEvaluator evaluates quality gates.
type QualityGateEvaluator struct {
	enabled          bool
	minMutationScore float64
}

// NewQualityGateEvaluator creates a new quality gate evaluator.
func NewQualityGateEvaluator(enabled bool, minMutationScore float64) *QualityGateEvaluator {
	return &QualityGateEvaluator{
		enabled:          enabled,
		minMutationScore: minMutationScore,
	}
}

// Evaluate evaluates the quality gate against mutation testing results.
func (e *QualityGateEvaluator) Evaluate(summary *report.Summary) *QualityGateResult {
	if summary != nil && len(summary.PackageFailures) > 0 {
		return &QualityGateResult{
			Pass:          false,
			MutationScore: summary.Statistics.Score,
			Reason:        fmt.Sprintf("tests do not pass without any mutation in %d package(s)", len(summary.PackageFailures)),
			NoScore:       summary.Statistics.Tested() == 0,
		}
	}

	if summary == nil || summary.TotalMutants == 0 {
		return &QualityGateResult{
			Pass:          true,
			MutationScore: 0.0,
			Reason:        "No mutants generated (skipped)",
			NoScore:       true,
		}
	}

	if stats := summary.Statistics; stats.Tested() == 0 {
		switch {
		case stats.Errors > 0:
			return &QualityGateResult{
				Reason:  fmt.Sprintf("no mutant could be tested: %d ended in an error", stats.Errors),
				NoScore: true,
			}
		case stats.NotViable == summary.TotalMutants:
			return &QualityGateResult{Pass: true, Reason: "No mutant compiles (skipped)", NoScore: true}
		}
	}

	// Use the mutation score from statistics (see report.MutationScore for the formula)
	mutationScore := summary.Statistics.Score

	if !e.enabled {
		return &QualityGateResult{
			Pass:          true,
			MutationScore: mutationScore,
			Reason:        "Quality gate disabled",
		}
	}

	// Check if score meets threshold
	if mutationScore >= e.minMutationScore {
		return &QualityGateResult{
			Pass:          true,
			MutationScore: mutationScore,
			Reason:        "Mutation score meets minimum threshold",
		}
	}

	return &QualityGateResult{
		Pass:          false,
		MutationScore: mutationScore,
		Reason:        fmt.Sprintf("Mutation score %.1f%% is below minimum threshold of %.1f%%", mutationScore, e.minMutationScore),
	}
}
