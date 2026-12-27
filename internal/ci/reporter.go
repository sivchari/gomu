package ci

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/goccy/go-json/jsontext"
	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/report"
)

const noQualityGateMessage = "No quality gate configured"

// Reporter generates CI-specific reports.
type Reporter struct {
	outputDir    string
	outputFormat string
}

// NewReporter creates a new Reporter.
func NewReporter(outputDir, outputFormat string) *Reporter {
	return &Reporter{
		outputDir:    outputDir,
		outputFormat: outputFormat,
	}
}

// Report represents a CI-specific mutation testing report.
type Report struct {
	Summary            *report.Summary     `json:"summary"`
	QualityGate        *QualityGateResult  `json:"qualityGate"`
	ChangedFiles       []ChangedFileReport `json:"changedFiles"`
	Recommendations    []string            `json:"recommendations"`
	MutationScore      float64             `json:"mutationScore"`
	TotalMutants       int                 `json:"totalMutants"`
	Killed             int                 `json:"killed"`
	Survived           int                 `json:"survived"`
	KilledPercentage   float64             `json:"killedPercentage"`
	SurvivedPercentage float64             `json:"survivedPercentage"`
	Duration           string              `json:"duration"`
	ProcessedFiles     int                 `json:"processedFiles"`
	TotalFiles         int                 `json:"totalFiles"`
	Timestamp          time.Time           `json:"timestamp"`
	Metadata           Metadata            `json:"metadata"`
}

// ChangedFileReport represents a report for a changed file.
type ChangedFileReport struct {
	Path   string  `json:"path"`
	Score  float64 `json:"score"`
	Status string  `json:"status"`
}

// Metadata contains CI-specific metadata.
type Metadata struct {
	Provider   string `json:"provider"`
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	PRNumber   int    `json:"prNumber,omitzero"`
	Actor      string `json:"actor"`
	RunID      string `json:"runId"`
	EventName  string `json:"eventName"`
}

// Generate generates and outputs CI-specific reports.
func (r *Reporter) Generate(summary *report.Summary, qualityGate *QualityGateEvaluator) error {
	// Evaluate quality gate
	var qualityResult *QualityGateResult
	if qualityGate != nil {
		qualityResult = qualityGate.Evaluate(summary)
	}

	switch r.outputFormat {
	case "json":
		return r.generateJSONReport(summary, qualityResult)
	case "html":
		return r.generateHTMLReport(summary, qualityResult)
	case "console":
		r.generateConsoleReport(summary, qualityResult)

		return nil
	default:
		return r.generateJSONReport(summary, qualityResult)
	}
}

// scoreText returns the score to display, or says that there is none.
func scoreText(score float64, qualityResult *QualityGateResult) string {
	if qualityResult != nil && qualityResult.NoScore {
		return report.NoScoreText
	}

	return fmt.Sprintf("%.1f%%", score)
}

// fileScoreText returns the score of a file to display, or says that there is
// none because none of its mutants was tested.
func fileScoreText(file *report.FileReport, score float64) string {
	if file.TotalMutants > 0 && file.Errors+file.NotViable == file.TotalMutants {
		return "n/a"
	}

	return fmt.Sprintf("%.1f%%", score)
}

// summaryScore computes the overall score from the summary when no quality gate supplied one.
func summaryScore(summary *report.Summary) float64 {
	return report.MutationScore(report.ScoreInput{
		Killed:    summary.KilledMutants,
		TimedOut:  summary.Statistics.TimedOut,
		Total:     summary.TotalMutants,
		NotViable: summary.Statistics.NotViable,
		Errors:    summary.Statistics.Errors,
	})
}

// generateJSONReport writes mutation-report.json: the document of the run with
// the verdict of the quality gate.
func (r *Reporter) generateJSONReport(summary *report.Summary, qualityResult *QualityGateResult) error {
	doc := report.NewDocument(summary)

	// A run without a file to mutate has no time of its own.
	if doc.Timestamp.IsZero() {
		doc.Timestamp = time.Now()
	}

	// Add quality gate results if available
	if qualityResult != nil {
		doc.MutationScore = &qualityResult.MutationScore
		doc.QualityGatePassed = qualityResult.Pass
		doc.QualityGateReason = qualityResult.Reason
	} else {
		score := summaryScore(summary)
		doc.MutationScore = &score
		doc.QualityGatePassed = "N/A"
		doc.QualityGateReason = noQualityGateMessage
	}

	if qualityResult != nil && qualityResult.NoScore {
		doc.MutationScore = nil
	}

	jsonData, err := json.Marshal(doc, jsonopt.Write, jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}

	filename := filepath.Join(r.outputDir, "mutation-report.json")

	if err := os.WriteFile(filename, jsonData, 0644); err != nil {
		return fmt.Errorf("failed to write JSON report: %w", err)
	}

	return nil
}

// generateHTMLReport generates an HTML report.
func (r *Reporter) generateHTMLReport(summary *report.Summary, qualityResult *QualityGateResult) error {
	// Build file details HTML
	fileDetailsHTML := ""

	for _, file := range sortedFiles(summary.Files) {
		score := report.MutationScore(report.ScoreInput{
			Killed:    file.KilledMutants,
			TimedOut:  file.TimedOut,
			Total:     file.TotalMutants,
			NotViable: file.NotViable,
			Errors:    file.Errors,
		})

		fileDetailsHTML += fmt.Sprintf(`
        <tr>
            <td>%s</td>
            <td>%d</td>
            <td>%d</td>
            <td>%d</td>
            <td>%d</td>
            <td>%d</td>
            <td>%s</td>
        </tr>`, displayPath(file.FilePath), file.TotalMutants, file.KilledMutants,
			file.TimedOut, file.NotViable, file.Errors, fileScoreText(file, score))
	}

	var (
		mutationScore     float64
		qualityGateStatus string
	)

	if qualityResult != nil {
		mutationScore = qualityResult.MutationScore
		switch {
		case qualityResult.Pass && qualityResult.NoScore:
			qualityGateStatus = "SKIPPED"
		case qualityResult.Pass:
			qualityGateStatus = "PASSED"
		default:
			qualityGateStatus = fmt.Sprintf("FAILED - %s", qualityResult.Reason)
		}
	} else {
		mutationScore = summaryScore(summary)
		qualityGateStatus = noQualityGateMessage
	}

	html := fmt.Sprintf(`<!DOCTYPE html>
<html>
<head>
    <title>Mutation Testing Report</title>
    <style>
        body { font-family: Arial, sans-serif; margin: 20px; }
        .header { background: #f5f5f5; padding: 20px; border-radius: 5px; }
        .score { font-size: 24px; font-weight: bold; color: %s; }
        table { border-collapse: collapse; width: 100%%; margin-top: 20px; }
        th, td { border: 1px solid #ddd; padding: 8px; text-align: left; }
        th { background-color: #f2f2f2; }
    </style>
</head>
<body>
    <div class="header">
        <h1>Mutation Testing Report</h1>
        <div class="score">Overall Score: %s</div>
        <p>Score formula: %s</p>
        <p>Quality Gate: %s</p>
    </div>
    <h2>Summary</h2>
    <p>Total Mutants: %d</p>
    <p>Killed: %d</p>
    <p>Timed out: %d</p>
    <p>Not viable: %d</p>
    <p>Errors: %d</p>
    <p>Files Analyzed: %d</p>
    <h2>File Details</h2>
    <table>
        <tr>
            <th>File</th>
            <th>Total Mutants</th>
            <th>Killed</th>
            <th>Timed Out</th>
            <th>Not Viable</th>
            <th>Errors</th>
            <th>Score</th>
        </tr>%s
    </table>
</body>
</html>`,
		r.getScoreColor(mutationScore),
		scoreText(mutationScore, qualityResult),
		report.ScoreFormula,
		qualityGateStatus,
		summary.TotalMutants,
		summary.KilledMutants,
		summary.Statistics.TimedOut,
		summary.Statistics.NotViable,
		summary.Statistics.Errors,
		len(summary.Files),
		fileDetailsHTML,
	)

	filename := filepath.Join(r.outputDir, "mutation-report.html")

	if err := os.WriteFile(filename, []byte(html), 0644); err != nil {
		return fmt.Errorf("failed to write HTML report: %w", err)
	}

	return nil
}

// generateConsoleReport prints a console report.
func (r *Reporter) generateConsoleReport(summary *report.Summary, qualityResult *QualityGateResult) {
	writeConsoleReport(os.Stdout, summary, qualityResult)
}

// writeConsoleReport writes the console report to w.
//
// A nil qualityResult prints the score computed from the summary and omits the gate line.
func writeConsoleReport(w io.Writer, summary *report.Summary, qualityResult *QualityGateResult) {
	score := summaryScore(summary)
	if qualityResult != nil {
		score = qualityResult.MutationScore
	}

	if qualityResult != nil && qualityResult.NoScore {
		fmt.Fprintf(w, "Mutation Score: %s\n", report.NoScoreText)
	} else {
		fmt.Fprintf(w, "Mutation Score: %.1f%% (%s)\n", score, report.ScoreFormula)
	}

	if qualityResult != nil {
		status := map[bool]string{true: "PASSED", false: "FAILED"}[qualityResult.Pass]
		if qualityResult.Pass && qualityResult.NoScore {
			status = "SKIPPED"
		}

		fmt.Fprintf(w, "Quality Gate: %s\n", status)
	}

	fmt.Fprintf(w, "Total Mutants: %d\n", summary.TotalMutants)
	fmt.Fprintf(w, "Killed: %d\n", summary.KilledMutants)

	if summary.Statistics.NotCovered > 0 {
		fmt.Fprintf(w, "Not covered: %d\n", summary.Statistics.NotCovered)
	}

	fmt.Fprintf(w, "Timed out: %d\n", summary.Statistics.TimedOut)
	fmt.Fprintf(w, "Not viable: %d\n", summary.Statistics.NotViable)
	fmt.Fprintf(w, "Errors: %d\n", summary.Statistics.Errors)
}

// getScoreColor returns color based on score.
func (r *Reporter) getScoreColor(score float64) string {
	if score >= 80 {
		return "#28a745"
	}

	if score >= 60 {
		return "#ffc107"
	}

	return "#dc3545"
}
