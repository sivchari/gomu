// Package report provides report generation functionality.
package report

import (
	"fmt"
	"html/template"
	"os"
	"strings"
	"time"

	"github.com/goccy/go-json/jsontext"
	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/mutation"
)

// Generator handles report generation.
type Generator struct {
	outputFormat string
}

// Summary contains the complete results of a mutation testing run.
type Summary struct {
	TotalFiles     int `json:"totalFiles"`
	ProcessedFiles int `json:"processedFiles"`
	TotalMutants   int `json:"totalMutants"`
	KilledMutants  int `json:"killedMutants"`
	// ReusedMutants is how many of Results were taken over from an earlier run
	// instead of being run (see mutation.Result.Reused).
	ReusedMutants int                    `json:"reusedMutants,omitzero"`
	Results       []mutation.Result      `json:"results"`
	Files         map[string]*FileReport `json:"files"`
	Duration      time.Duration          `json:"duration"`
	Statistics    Statistics             `json:"statistics"`
	Timestamp     time.Time              `json:"timestamp"`
	Version       string                 `json:"version,omitempty"`
	// PackageFailures lists the packages that were left untested.
	PackageFailures []PackageFailure `json:"packageFailures,omitempty"`
	// UnreliableTests lists the tests that were not used to judge mutants.
	UnreliableTests []UnreliableTest `json:"unreliableTests,omitempty"`
	// Part is set in the report of one part of a split run, whose file names
	// are relative to the module root.
	Part *Part `json:"part,omitempty"`
	// Gate is present when the caller requested a score threshold.
	Gate *Gate `json:"-"`
}

// Gate is the verdict and explanation of a requested score threshold.
type Gate struct {
	Passed bool
	Reason string
}

// PackageFailure is a package whose tests do not pass without any mutation, so
// that none of its mutants could be tested.
type PackageFailure struct {
	Package string `json:"package"`
	Reason  string `json:"reason"`
	// Output is the first lines that say what went wrong.
	Output string `json:"output,omitempty"`
}

// UnreliableTest is a test that failed without any mutation in one run and
// passed so in another.
type UnreliableTest struct {
	Package string `json:"package"`
	Test    string `json:"test"`
	// Output is the first lines of the output of a run it failed in.
	Output string `json:"output,omitempty"`
}

// FileReport represents a report for a single file.
type FileReport struct {
	FilePath      string `json:"filePath"`
	TotalMutants  int    `json:"totalMutants"`
	KilledMutants int    `json:"killedMutants"`
	Survived      int    `json:"survived"`
	TimedOut      int    `json:"timedOut"`
	Errors        int    `json:"errors"`
	NotViable     int    `json:"notViable"`
	// NotCovered counts the mutants no test runs. They stay in TotalMutants
	// and so in the score, as survivors do.
	NotCovered    int     `json:"notCovered,omitzero"`
	MutationScore float64 `json:"mutationScore"`
}

// Statistics contains aggregated mutation testing statistics.
type Statistics struct {
	Killed        int                       `json:"killed"`
	Survived      int                       `json:"survived"`
	NotCovered    int                       `json:"notCovered,omitzero"`
	TimedOut      int                       `json:"timedOut"`
	Errors        int                       `json:"errors"`
	NotViable     int                       `json:"notViable"`
	Score         float64                   `json:"mutationScore"`
	Coverage      float64                   `json:"lineCoverage,omitzero"`
	MutationTypes map[string]TypeStatistics `json:"mutationTypes,omitempty"`
}

// Tested returns the number of mutants whose tests gave a verdict. When it is
// zero there is no mutation score: Score says nothing about the tests.
func (s Statistics) Tested() int {
	return s.Killed + s.Survived + s.NotCovered + s.TimedOut
}

// NoScoreText stands where a mutation score would when nothing was tested.
const NoScoreText = "none (nothing was tested)"

// ScoreText returns the score as it is displayed, with its formula.
func (s Statistics) ScoreText() string {
	if s.Tested() == 0 {
		return NoScoreText
	}

	return fmt.Sprintf("%.1f%% (%s)", s.Score, ScoreFormula)
}

// MarshalJSONTo writes mutationScore as null when nothing was tested, so that
// it is not read as a score of zero.
func (s Statistics) MarshalJSONTo(enc *jsontext.Encoder) error {
	type plain Statistics

	out := struct {
		plain

		Score *float64 `json:"mutationScore"`
	}{plain: plain(s)}

	if s.Tested() > 0 {
		out.Score = &s.Score
	}

	// The options of the document that holds the statistics apply.
	if err := json.MarshalEncode(enc, out); err != nil {
		return fmt.Errorf("failed to marshal statistics: %w", err)
	}

	return nil
}

// TypeStatistics contains statistics for a specific mutation type.
type TypeStatistics struct {
	Total    int `json:"total"`
	Killed   int `json:"killed"`
	Survived int `json:"survived"`
	// NotCovered is the mutants of the type that no test runs.
	NotCovered int `json:"notCovered,omitzero"`
}

// ScoreFormula describes how MutationScore is computed, for display next to a score.
const ScoreFormula = "(killed + timed out) / (total - not viable - errors)"

// ScoreInput holds the mutant counts MutationScore needs.
type ScoreInput struct {
	Killed    int
	TimedOut  int
	Total     int
	NotViable int
	Errors    int
}

// MutationScore returns (Killed + TimedOut) / (Total - NotViable - Errors) as a percentage.
//
// NOT_VIABLE mutants fail to compile and ERROR mutants never ran any test, so
// neither says anything about the tests and both leave the denominator.
// NOT_COVERED mutants stay in it: code that no test runs is code the tests do
// not check, which is what a surviving mutant says as well.
// TIMED_OUT mutants count as detected because the tests did not let them through.
// It returns 0 when no mutants remain in the denominator.
func MutationScore(in ScoreInput) float64 {
	evaluated := in.Total - in.NotViable - in.Errors
	if evaluated <= 0 {
		return 0
	}

	return float64(in.Killed+in.TimedOut) / float64(evaluated) * 100
}

// New creates a new report generator with the specified output format.
// Supported formats: "json", "html", "text", "console".
func New(outputFormat string) (*Generator, error) {
	if outputFormat == "" {
		outputFormat = "console"
	}

	return &Generator{
		outputFormat: outputFormat,
	}, nil
}

const gomuVersion = "0.1.0"

// Generate creates and outputs the mutation testing report.
func (g *Generator) Generate(summary *Summary) error {
	g.Prepare(summary)

	return g.Write(summary, false)
}

// Prepare counts the results before the threshold is evaluated.
func (g *Generator) Prepare(summary *Summary) {
	summary.Statistics = g.calculateStatistics(summary.Results)
	summary.KilledMutants = summary.Statistics.Killed
	summary.Timestamp = time.Now()
	summary.Version = gomuVersion
}

// Write writes the prepared summary in the requested format and optionally in JSON.
func (g *Generator) Write(summary *Summary, companionJSON bool) error {
	var err error

	switch g.outputFormat {
	case "json":
		return g.generateJSON(summary)
	case "html":
		err = g.generateHTML(summary)
	case "text":
		err = g.generateText(summary)
	default:
		fmt.Print(consoleSummary(summary))
	}

	if err == nil && companionJSON {
		return g.generateJSON(summary)
	}

	return err
}

func (g *Generator) calculateStatistics(results []mutation.Result) Statistics {
	stats := Statistics{
		MutationTypes: make(map[string]TypeStatistics),
	}

	for _, result := range results {
		switch result.Status {
		case mutation.StatusKilled:
			stats.Killed++
		case mutation.StatusSurvived:
			stats.Survived++
		case mutation.StatusNotCovered:
			stats.NotCovered++
		case mutation.StatusTimedOut:
			stats.TimedOut++
		case mutation.StatusError:
			stats.Errors++
		case mutation.StatusNotViable:
			stats.NotViable++
		}

		// Track mutation type statistics
		mutationType := result.Mutant.DisplayName()
		if mutationType == "" {
			mutationType = "unknown"
		}

		typeStats := stats.MutationTypes[mutationType]
		typeStats.Total++

		switch result.Status {
		case mutation.StatusKilled:
			typeStats.Killed++
		case mutation.StatusSurvived:
			typeStats.Survived++
		case mutation.StatusNotCovered:
			typeStats.NotCovered++
		}

		stats.MutationTypes[mutationType] = typeStats
	}

	stats.Score = MutationScore(ScoreInput{
		Killed:    stats.Killed,
		TimedOut:  stats.TimedOut,
		Total:     len(results),
		NotViable: stats.NotViable,
		Errors:    stats.Errors,
	})

	return stats
}

func (g *Generator) generateJSON(summary *Summary) error {
	data, err := json.Marshal(NewDocument(summary), jsonopt.Write, jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("failed to marshal summary: %w", err)
	}

	outputFile := "mutation-report.json"
	if err := os.WriteFile(outputFile, data, 0600); err != nil {
		return fmt.Errorf("failed to write output file: %w", err)
	}

	fmt.Printf("Report written to %s\n", outputFile)

	return nil
}

func (g *Generator) generateText(summary *Summary) error {
	output := g.formatTextReport(summary)

	outputFile := "mutation-report.txt"
	if err := os.WriteFile(outputFile, []byte(output), 0600); err != nil {
		return fmt.Errorf("failed to write output file: %w", err)
	}

	fmt.Printf("Report written to %s\n", outputFile)

	return nil
}

func (g *Generator) formatTextReport(summary *Summary) string {
	stats := summary.Statistics

	report := fmt.Sprintf(`
Mutation Testing Report
=======================

Summary:
  Files processed: %d/%d
  Total mutants:   %d
%s  Duration:        %v

Results:
  Killed:     %d (%.1f%%)
  Survived:   %d (%.1f%%)
%s  Timed out:  %d (%.1f%%)
  Errors:     %d (%.1f%%)
  Not viable: %d (%.1f%%)

Mutation Score: %s

`,
		summary.ProcessedFiles, summary.TotalFiles,
		summary.TotalMutants,
		reusedLine(summary.ReusedMutants),
		summary.Duration,
		stats.Killed, percentage(stats.Killed, summary.TotalMutants),
		stats.Survived, percentage(stats.Survived, summary.TotalMutants),
		notCoveredLine(stats.NotCovered, summary.TotalMutants),
		stats.TimedOut, percentage(stats.TimedOut, summary.TotalMutants),
		stats.Errors, percentage(stats.Errors, summary.TotalMutants),
		stats.NotViable, percentage(stats.NotViable, summary.TotalMutants),
		stats.ScoreText(),
	)

	if len(summary.PackageFailures) > 0 {
		report += "Packages Not Tested (their tests do not pass without any mutation):\n"

		for _, f := range summary.PackageFailures {
			report += fmt.Sprintf("  %s: %s\n", f.Package, f.Reason)
		}
	}

	// Add details for survived mutants
	if stats.Survived > 0 {
		report += "\nSurvived Mutants:\n"
		report += "=================\n"

		for _, result := range summary.Results {
			if result.Status == mutation.StatusSurvived {
				report += fmt.Sprintf("  %s:%d:%d - %s (%s -> %s)\n",
					result.Mutant.FilePath,
					result.Mutant.Line,
					result.Mutant.Column,
					result.Mutant.Description,
					result.Mutant.Original,
					result.Mutant.Mutated,
				)
			}
		}
	}

	if stats.NotCovered > 0 {
		report += "\nNot Covered Mutants (no test runs the code):\n"
		report += "============================================\n"

		for _, result := range summary.Results {
			if result.Status == mutation.StatusNotCovered {
				report += fmt.Sprintf("  %s:%d:%d - %s (%s -> %s)\n",
					result.Mutant.FilePath,
					result.Mutant.Line,
					result.Mutant.Column,
					result.Mutant.Description,
					result.Mutant.Original,
					result.Mutant.Mutated,
				)
			}
		}
	}

	return report
}

// reusedLine is the line of the summary that counts the results taken over from
// an earlier run. It is empty when none were.
func reusedLine(n int) string {
	if n == 0 {
		return ""
	}

	return fmt.Sprintf("  Reused results:  %d\n", n)
}

// notCoveredLine is the line of the results that counts the mutants no test
// runs. It is empty for a run that had none, which is every run that did not
// choose tests.
func notCoveredLine(n, total int) string {
	if n == 0 {
		return ""
	}

	return fmt.Sprintf("  Not covered: %d (%.1f%%)\n", n, percentage(n, total))
}

func (g *Generator) generateHTML(summary *Summary) error {
	funcMap := template.FuncMap{
		"percentage":   percentage,
		"scoreFormula": func() string { return ScoreFormula },
	}

	tmpl, err := template.New("html_report").Funcs(funcMap).Parse(htmlTemplate)
	if err != nil {
		return fmt.Errorf("failed to parse HTML template: %w", err)
	}

	var output strings.Builder
	if err := tmpl.Execute(&output, summary); err != nil {
		return fmt.Errorf("failed to execute HTML template: %w", err)
	}

	outputFile := "mutation-report.html"
	if err := os.WriteFile(outputFile, []byte(output.String()), 0600); err != nil {
		return fmt.Errorf("failed to write HTML output file: %w", err)
	}

	fmt.Printf("Report written to %s\n", outputFile)

	return nil
}

// htmlTemplate is the template for HTML reports. What it shows comes from the
// code under test and the output of its tests, so it is executed by
// html/template, which escapes each value for where it stands: none of them is
// escaped here, and none is to be turned into template.HTML or its relatives.
const htmlTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>Gomu Mutation Testing Report</title>
    <style>
        body {
            font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif;
            margin: 0;
            padding: 20px;
            background: linear-gradient(135deg, #667eea 0%, #764ba2 100%);
            min-height: 100vh;
        }
        .container {
            max-width: 1400px;
            margin: 0 auto;
            background: white;
            border-radius: 12px;
            box-shadow: 0 10px 30px rgba(0,0,0,0.2);
            padding: 0;
            overflow: hidden;
        }
        .header {
            background: linear-gradient(135deg, #667eea 0%, #764ba2 100%);
            color: white;
            padding: 30px;
            text-align: center;
            position: relative;
        }
        .header::before {
            content: '';
            position: absolute;
            top: -50%;
            left: -50%;
            width: 200%;
            height: 200%;
            background: repeating-linear-gradient(
                45deg,
                transparent,
                transparent 10px,
                rgba(255,255,255,0.1) 10px,
                rgba(255,255,255,0.1) 20px
            );
            animation: move 20s linear infinite;
        }
        @keyframes move {
            0% { transform: translate(-50%, -50%) rotate(0deg); }
            100% { transform: translate(-50%, -50%) rotate(360deg); }
        }
        h1 {
            margin: 0;
            font-size: 2.5em;
            font-weight: 700;
            text-shadow: 2px 2px 4px rgba(0,0,0,0.3);
            z-index: 1;
            position: relative;
        }
        .subtitle {
            margin-top: 10px;
            font-size: 1.1em;
            opacity: 0.9;
            z-index: 1;
            position: relative;
        }
        .content {
            padding: 30px;
        }
        .summary-grid {
            display: grid;
            grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
            gap: 20px;
            margin-bottom: 30px;
        }
        .summary-card {
            background: linear-gradient(135deg, #f8f9fa 0%, #e9ecef 100%);
            padding: 25px;
            border-radius: 8px;
            border-left: 4px solid #3498db;
            box-shadow: 0 4px 6px rgba(0,0,0,0.1);
            transition: transform 0.3s ease;
        }
        .summary-card:hover {
            transform: translateY(-2px);
            box-shadow: 0 8px 15px rgba(0,0,0,0.15);
        }
        .summary-card h3 {
            margin: 0 0 15px 0;
            color: #2c3e50;
            font-size: 16px;
            font-weight: 600;
        }
        .summary-card .value {
            font-size: 28px;
            font-weight: bold;
            color: #2c3e50;
        }
        .mutation-score {
            text-align: center;
            margin: 30px 0;
            padding: 30px;
            background: linear-gradient(135deg, #667eea 0%, #764ba2 100%);
            color: white;
            border-radius: 12px;
            box-shadow: 0 8px 20px rgba(102, 126, 234, 0.3);
        }
        .mutation-score h2 {
            margin: 0 0 15px 0;
            font-size: 20px;
            font-weight: 600;
        }
        .score-value {
            font-size: 64px;
            font-weight: bold;
            margin: 0;
            text-shadow: 2px 2px 4px rgba(0,0,0,0.3);
        }
        .score-formula {
            margin: 10px 0 0 0;
            font-size: 14px;
            opacity: 0.9;
        }
        .score-indicator {
            display: inline-block;
            width: 20px;
            height: 20px;
            border-radius: 50%;
            margin-left: 10px;
            vertical-align: middle;
        }
        .score-excellent { background: #27ae60; }
        .score-good { background: #f39c12; }
        .score-poor { background: #e74c3c; }
        .statistics {
            margin-bottom: 30px;
        }
        .stats-grid {
            display: grid;
            grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
            gap: 20px;
        }
        .stat-item {
            background: white;
            padding: 20px;
            border-radius: 8px;
            border: 1px solid #e0e0e0;
            text-align: center;
            box-shadow: 0 4px 6px rgba(0,0,0,0.1);
            transition: transform 0.3s ease;
        }
        .stat-item:hover {
            transform: translateY(-2px);
            box-shadow: 0 8px 15px rgba(0,0,0,0.15);
        }
        .stat-item.killed { border-left: 4px solid #27ae60; }
        .stat-item.survived { border-left: 4px solid #e74c3c; }
        .stat-item.not-covered { border-left: 4px solid #e67e22; }
        .stat-item.timed-out { border-left: 4px solid #f39c12; }
        .stat-item.error { border-left: 4px solid #e67e22; }
        .stat-item.not-viable { border-left: 4px solid #8e44ad; }
        .stat-number {
            font-size: 32px;
            font-weight: bold;
            margin-bottom: 8px;
        }
        .stat-label {
            font-size: 14px;
            color: #7f8c8d;
            text-transform: uppercase;
            letter-spacing: 0.8px;
            font-weight: 600;
        }
        .mutation-breakdown {
            margin-bottom: 30px;
        }
        .mutation-breakdown h2 {
            color: #2c3e50;
            border-bottom: 2px solid #3498db;
            padding-bottom: 10px;
            margin-bottom: 20px;
        }
        .mutation-types {
            display: grid;
            grid-template-columns: repeat(auto-fit, minmax(300px, 1fr));
            gap: 20px;
            margin-bottom: 30px;
        }
        .mutation-type-card {
            background: #f8f9fa;
            padding: 20px;
            border-radius: 8px;
            border-left: 4px solid #9b59b6;
            box-shadow: 0 4px 6px rgba(0,0,0,0.1);
        }
        .mutation-type-card h3 {
            margin: 0 0 10px 0;
            color: #2c3e50;
            font-size: 18px;
            text-transform: capitalize;
        }
        .type-stats {
            display: flex;
            justify-content: space-between;
            margin-bottom: 10px;
        }
        .type-stat {
            text-align: center;
        }
        .type-stat .number {
            font-size: 20px;
            font-weight: bold;
            color: #2c3e50;
        }
        .type-stat .label {
            font-size: 12px;
            color: #7f8c8d;
            text-transform: uppercase;
        }
        .progress-bar {
            background: #e0e0e0;
            border-radius: 10px;
            height: 8px;
            overflow: hidden;
            margin-top: 10px;
        }
        .progress-fill {
            height: 100%;
            background: linear-gradient(90deg, #27ae60 0%, #2ecc71 100%);
            transition: width 0.3s ease;
        }
        .file-reports {
            margin-bottom: 30px;
        }
        .file-reports h2 {
            color: #2c3e50;
            border-bottom: 2px solid #3498db;
            padding-bottom: 10px;
            margin-bottom: 20px;
        }
        .file-grid {
            display: grid;
            grid-template-columns: repeat(auto-fit, minmax(400px, 1fr));
            gap: 20px;
        }
        .file-card {
            background: white;
            border-radius: 8px;
            border: 1px solid #e0e0e0;
            overflow: hidden;
            box-shadow: 0 4px 6px rgba(0,0,0,0.1);
            transition: transform 0.3s ease;
        }
        .file-card:hover {
            transform: translateY(-2px);
            box-shadow: 0 8px 15px rgba(0,0,0,0.15);
        }
        .file-header {
            background: #f8f9fa;
            padding: 15px;
            border-bottom: 1px solid #e0e0e0;
        }
        .file-path {
            font-family: 'Monaco', 'Consolas', monospace;
            font-size: 14px;
            color: #2c3e50;
            font-weight: 600;
            word-break: break-all;
        }
        .file-stats {
            padding: 15px;
            display: flex;
            justify-content: space-between;
            align-items: center;
        }
        .file-score {
            font-size: 24px;
            font-weight: bold;
            color: #2c3e50;
        }
        .file-mutants {
            color: #7f8c8d;
            font-size: 14px;
        }
        .detailed-analysis {
            margin-top: 30px;
        }
        .detailed-analysis h2 {
            color: #2c3e50;
            border-bottom: 2px solid #3498db;
            padding-bottom: 10px;
            margin-bottom: 20px;
        }
        .mutant-badges {
            display: flex;
            gap: 8px;
            align-items: center;
        }
        .mutant-status {
            padding: 4px 8px;
            border-radius: 4px;
            font-size: 12px;
            font-weight: 600;
            text-transform: uppercase;
        }
        .mutant-status.KILLED {
            background: #d4edda;
            color: #155724;
        }
        .mutant-status.SURVIVED {
            background: #f8d7da;
            color: #721c24;
        }
        .mutant-status.NOT_COVERED {
            background: #fde8d0;
            color: #8a4b08;
        }
        .mutant-status.TIMED_OUT {
            background: #fff3cd;
            color: #856404;
        }
        .mutant-status.ERROR {
            background: #e2e3e5;
            color: #383d41;
        }
        .mutant-status.NOT_VIABLE {
            background: #e8d5f0;
            color: #5a2d6e;
        }
        .mutant-item.KILLED {
            border-left-color: #28a745;
        }
        .mutant-item.SURVIVED {
            border-left-color: #dc3545;
        }
        .mutant-item.NOT_COVERED {
            border-left-color: #e67e22;
        }
        .mutant-item.TIMED_OUT {
            border-left-color: #ffc107;
        }
        .mutant-item.ERROR {
            border-left-color: #6c757d;
        }
        .mutant-item.NOT_VIABLE {
            border-left-color: #8e44ad;
        }
        .filters {
            margin-bottom: 20px;
            display: flex;
            gap: 10px;
            flex-wrap: wrap;
            align-items: center;
        }
        .filter-btn {
            padding: 8px 16px;
            border: 2px solid #3498db;
            background: white;
            color: #3498db;
            border-radius: 20px;
            cursor: pointer;
            transition: all 0.3s ease;
            font-size: 14px;
            font-weight: 600;
        }
        .filter-btn:hover,
        .filter-btn.active {
            background: #3498db;
            color: white;
        }
        .mutant-list {
            background: #fff5f5;
            border-radius: 8px;
            padding: 20px;
            margin-top: 15px;
        }
        .mutant-item {
            background: white;
            margin-bottom: 20px;
            padding: 20px;
            border-radius: 8px;
            border-left: 4px solid #e74c3c;
            box-shadow: 0 4px 6px rgba(0,0,0,0.1);
            transition: transform 0.3s ease;
        }
        .mutant-item:hover {
            transform: translateY(-2px);
            box-shadow: 0 8px 15px rgba(0,0,0,0.15);
        }
        .mutant-item:last-child {
            margin-bottom: 0;
        }
        .mutant-header {
            display: flex;
            justify-content: space-between;
            align-items: center;
            margin-bottom: 15px;
        }
        .mutant-location {
            font-family: 'Monaco', 'Consolas', monospace;
            background: #f8f9fa;
            padding: 6px 12px;
            border-radius: 4px;
            font-size: 14px;
            color: #e74c3c;
            font-weight: 600;
        }
        .mutant-type {
            background: #9b59b6;
            color: white;
            padding: 4px 8px;
            border-radius: 4px;
            font-size: 12px;
            font-weight: 600;
            text-transform: uppercase;
        }
        .mutant-description {
            margin: 10px 0;
            color: #2c3e50;
            font-size: 16px;
        }
        .mutant-change {
            font-family: 'Monaco', 'Consolas', monospace;
            background: #f8f9fa;
            padding: 12px;
            border-radius: 6px;
            font-size: 14px;
            margin-top: 10px;
            border: 1px solid #e0e0e0;
        }
        .mutant-function {
            margin: 10px 0;
            color: #6c757d;
            font-size: 14px;
        }
        .mutant-function code {
            background: #f8f9fa;
            padding: 2px 6px;
            border-radius: 3px;
            font-family: 'Monaco', 'Consolas', monospace;
            color: #495057;
        }
        .mutant-context {
            margin-top: 15px;
            border-top: 1px solid #e0e0e0;
            padding-top: 15px;
        }
        .mutant-context h4 {
            margin: 0 0 10px 0;
            color: #495057;
            font-size: 14px;
        }
        .mutant-context pre {
            background: #f8f9fa;
            padding: 12px;
            border-radius: 6px;
            border: 1px solid #e0e0e0;
            overflow-x: auto;
            margin: 0;
        }
        .mutant-context code {
            font-family: 'Monaco', 'Consolas', monospace;
            font-size: 13px;
            color: #495057;
            line-height: 1.4;
        }
        .test-execution {
            margin-top: 15px;
            border-top: 1px solid #e0e0e0;
            padding-top: 15px;
        }
        .test-execution h4 {
            margin: 0 0 12px 0;
            color: #495057;
            font-size: 14px;
        }
        .test-summary {
            display: flex;
            gap: 15px;
            margin-bottom: 15px;
            flex-wrap: wrap;
        }
        .test-stat {
            background: #e9ecef;
            padding: 4px 8px;
            border-radius: 4px;
            font-size: 12px;
            font-weight: 600;
        }
        .test-stat.failed {
            background: #f8d7da;
            color: #721c24;
        }
        .test-details {
            background: #f8f9fa;
            border-radius: 6px;
            padding: 12px;
            border: 1px solid #e0e0e0;
        }
        .test-item {
            background: white;
            margin-bottom: 10px;
            padding: 10px;
            border-radius: 4px;
            border-left: 3px solid #6c757d;
        }
        .test-item:last-child {
            margin-bottom: 0;
        }
        .test-item.PASS {
            border-left-color: #28a745;
        }
        .test-item.FAIL {
            border-left-color: #dc3545;
        }
        .test-item.SKIP {
            border-left-color: #ffc107;
        }
        .test-name {
            font-weight: 600;
            font-size: 13px;
            color: #495057;
            margin-bottom: 5px;
        }
        .test-info {
            display: flex;
            gap: 10px;
            align-items: center;
            margin-bottom: 5px;
        }
        .test-package {
            font-size: 11px;
            color: #6c757d;
            background: #e9ecef;
            padding: 2px 6px;
            border-radius: 3px;
            font-family: 'Monaco', 'Consolas', monospace;
        }
        .test-status {
            font-size: 11px;
            font-weight: 600;
            padding: 2px 6px;
            border-radius: 3px;
            text-transform: uppercase;
        }
        .test-status.PASS {
            background: #d4edda;
            color: #155724;
        }
        .test-status.FAIL {
            background: #f8d7da;
            color: #721c24;
        }
        .test-status.SKIP {
            background: #fff3cd;
            color: #856404;
        }
        .test-duration {
            font-size: 11px;
            color: #6c757d;
            font-family: 'Monaco', 'Consolas', monospace;
        }
        .test-output {
            font-family: 'Monaco', 'Consolas', monospace;
            font-size: 11px;
            color: #6c757d;
            background: #f8f9fa;
            padding: 8px;
            border-radius: 3px;
            margin-top: 5px;
            white-space: pre-wrap;
            word-break: break-all;
        }
        .original { 
            color: #e74c3c; 
            font-weight: bold;
            background: #ffeaea;
            padding: 2px 4px;
            border-radius: 3px;
        }
        .mutated { 
            color: #27ae60; 
            font-weight: bold;
            background: #eafbea;
            padding: 2px 4px;
            border-radius: 3px;
        }
        .timestamp {
            text-align: center;
            color: #7f8c8d;
            font-size: 12px;
            margin-top: 40px;
            padding-top: 20px;
            border-top: 1px solid #e0e0e0;
        }
        .footer {
            background: #f8f9fa;
            padding: 20px;
            text-align: center;
            color: #7f8c8d;
            font-size: 14px;
            border-top: 1px solid #e0e0e0;
        }
        .gomu-badge {
            background: linear-gradient(135deg, #667eea 0%, #764ba2 100%);
            color: white;
            padding: 6px 12px;
            border-radius: 20px;
            font-size: 12px;
            font-weight: 600;
            text-decoration: none;
            display: inline-block;
            margin-top: 10px;
        }
        @media (max-width: 768px) {
            .summary-grid, .stats-grid, .mutation-types, .file-grid {
                grid-template-columns: 1fr;
            }
            .score-value {
                font-size: 48px;
            }
            .filters {
                justify-content: center;
            }
            .mutant-header {
                flex-direction: column;
                align-items: flex-start;
                gap: 10px;
            }
        }
    </style>
    <script>
        document.addEventListener('DOMContentLoaded', function() {
            // Filter functionality
            const filterBtns = document.querySelectorAll('.filter-btn');
            const mutantItems = document.querySelectorAll('.mutant-item');
            
            filterBtns.forEach(btn => {
                btn.addEventListener('click', function() {
                    const filter = this.dataset.filter;
                    
                    // Update active button
                    filterBtns.forEach(b => b.classList.remove('active'));
                    this.classList.add('active');
                    
                    // Filter mutants
                    mutantItems.forEach(item => {
                        const type = item.dataset.type;
                        const status = item.dataset.status;
                        
                        let shouldShow = false;
                        
                        if (filter === 'all') {
                            shouldShow = true;
                        } else if (filter === 'SURVIVED' || filter === 'NOT_COVERED' || filter === 'KILLED' || filter === 'TIMED_OUT' || filter === 'ERROR' || filter === 'NOT_VIABLE') {
                            shouldShow = status === filter;
                        } else {
                            shouldShow = type === filter;
                        }
                        
                        if (shouldShow) {
                            item.style.display = 'block';
                        } else {
                            item.style.display = 'none';
                        }
                    });
                });
            });
            
            // Animate progress bars
            const progressBars = document.querySelectorAll('.progress-fill');
            progressBars.forEach(bar => {
                const width = bar.dataset.width;
                setTimeout(() => {
                    bar.style.width = width + '%';
                }, 100);
            });
            
            // Add score indicator
            const scoreValue = parseFloat(document.querySelector('.score-value').textContent);
            const scoreIndicator = document.createElement('span');
            scoreIndicator.className = 'score-indicator';
            
            if (isNaN(scoreValue)) {
                return;
            }

            if (scoreValue >= 80) {
                scoreIndicator.classList.add('score-excellent');
            } else if (scoreValue >= 60) {
                scoreIndicator.classList.add('score-good');
            } else {
                scoreIndicator.classList.add('score-poor');
            }
            
            document.querySelector('.score-value').appendChild(scoreIndicator);
        });
    </script>
</head>
<body>
    <div class="container">
        <div class="header">
            <h1>🧬 Gomu Mutation Testing Report</h1>
            <div class="subtitle">Advanced Go Mutation Testing Analysis</div>
        </div>
        
        <div class="content">
            <div class="summary-grid">
                <div class="summary-card">
                    <h3>📁 Files Processed</h3>
                    <div class="value">{{.ProcessedFiles}}/{{.TotalFiles}}</div>
                </div>
                <div class="summary-card">
                    <h3>🧪 Total Mutants</h3>
                    <div class="value">{{.TotalMutants}}</div>
                </div>
                <div class="summary-card">
                    <h3>⏱️ Duration</h3>
                    <div class="value">{{.Duration}}</div>
                </div>
                <div class="summary-card">
                    <h3>💀 Killed Rate</h3>
                    <div class="value">{{printf "%.1f" (percentage .Statistics.Killed .TotalMutants)}}%</div>
                </div>
            </div>
            
            {{if .PackageFailures}}
            <div class="mutant-list">
                <h2>Packages not tested: their tests do not pass without any mutation</h2>
                {{range .PackageFailures}}
                <div class="mutant-item">
                    <div class="mutant-description">{{.Package}}: {{.Reason}}</div>
                    <pre><code>{{.Output}}</code></pre>
                </div>
                {{end}}
            </div>
            {{end}}

            <div class="mutation-score">
                <h2>🎯 Mutation Score</h2>
                <div class="score-value">{{if .Statistics.Tested}}{{printf "%.1f" .Statistics.Score}}%{{else}}none (nothing was tested){{end}}</div>
                <p class="score-formula">{{scoreFormula}}</p>
            </div>
            
            <div class="statistics">
                <div class="stats-grid">
                    <div class="stat-item killed">
                        <div class="stat-number">{{.Statistics.Killed}}</div>
                        <div class="stat-label">Killed ({{printf "%.1f" (percentage .Statistics.Killed .TotalMutants)}}%)</div>
                    </div>
                    <div class="stat-item survived">
                        <div class="stat-number">{{.Statistics.Survived}}</div>
                        <div class="stat-label">Survived ({{printf "%.1f" (percentage .Statistics.Survived .TotalMutants)}}%)</div>
                    </div>
                    {{if .Statistics.NotCovered}}
                    <div class="stat-item not-covered">
                        <div class="stat-number">{{.Statistics.NotCovered}}</div>
                        <div class="stat-label">Not Covered ({{printf "%.1f" (percentage .Statistics.NotCovered .TotalMutants)}}%)</div>
                    </div>
                    {{end}}
                    <div class="stat-item timed-out">
                        <div class="stat-number">{{.Statistics.TimedOut}}</div>
                        <div class="stat-label">Timed Out ({{printf "%.1f" (percentage .Statistics.TimedOut .TotalMutants)}}%)</div>
                    </div>
                    <div class="stat-item error">
                        <div class="stat-number">{{.Statistics.Errors}}</div>
                        <div class="stat-label">Errors ({{printf "%.1f" (percentage .Statistics.Errors .TotalMutants)}}%)</div>
                    </div>
                    <div class="stat-item not-viable">
                        <div class="stat-number">{{.Statistics.NotViable}}</div>
                        <div class="stat-label">Not Viable ({{printf "%.1f" (percentage .Statistics.NotViable .TotalMutants)}}%)</div>
                    </div>
                </div>
            </div>
            
            {{if .Statistics.MutationTypes}}
            <div class="mutation-breakdown">
                <h2>🔬 Mutation Type Analysis</h2>
                <div class="mutation-types">
                    {{range $type, $stats := .Statistics.MutationTypes}}
                    <div class="mutation-type-card">
                        <h3>{{$type}}</h3>
                        <div class="type-stats">
                            <div class="type-stat">
                                <div class="number">{{$stats.Total}}</div>
                                <div class="label">Total</div>
                            </div>
                            <div class="type-stat">
                                <div class="number">{{$stats.Killed}}</div>
                                <div class="label">Killed</div>
                            </div>
                            <div class="type-stat">
                                <div class="number">{{$stats.Survived}}</div>
                                <div class="label">Survived</div>
                            </div>
                        </div>
                        <div class="progress-bar">
                            <div class="progress-fill" data-width="{{printf "%.1f" (percentage $stats.Killed $stats.Total)}}"></div>
                        </div>
                    </div>
                    {{end}}
                </div>
            </div>
            {{end}}
            
            {{if .Files}}
            <div class="file-reports">
                <h2>📊 File-level Analysis</h2>
                <div class="file-grid">
                    {{range $path, $file := .Files}}
                    <div class="file-card">
                        <div class="file-header">
                            <div class="file-path">{{$path}}</div>
                        </div>
                        <div class="file-stats">
                            <div class="file-score">{{printf "%.1f" $file.MutationScore}}%</div>
                            <div class="file-mutants">{{$file.KilledMutants}}/{{$file.TotalMutants}} killed</div>
                        </div>
                    </div>
                    {{end}}
                </div>
            </div>
            {{end}}
            
            <div class="detailed-analysis">
                <h2>🔍 Detailed Mutant Analysis</h2>
                <div class="filters">
                    <button class="filter-btn active" data-filter="all">All Status</button>
                    <button class="filter-btn" data-filter="SURVIVED">Survived</button>
                    <button class="filter-btn" data-filter="NOT_COVERED">Not Covered</button>
                    <button class="filter-btn" data-filter="KILLED">Killed</button>
                    <button class="filter-btn" data-filter="NOT_VIABLE">Not Viable</button>
                    <button class="filter-btn" data-filter="arithmetic">Arithmetic</button>
                    <button class="filter-btn" data-filter="conditional">Conditional</button>
                    <button class="filter-btn" data-filter="logical">Logical</button>
                </div>
                <div class="mutant-list">
                    {{range .Results}}
                    <div class="mutant-item {{.Status}}" data-type="{{.Mutant.DisplayName}}" data-status="{{.Status}}">
                        <div class="mutant-header">
                            <div class="mutant-location">{{.Mutant.FilePath}}:{{.Mutant.Line}}:{{.Mutant.Column}}</div>
                            <div class="mutant-badges">
                                <div class="mutant-type">{{.Mutant.MutatorLabel}}</div>
                                <div class="mutant-status {{.Status}}">{{.Status}}</div>
                            </div>
                        </div>
                        {{if .Mutant.Function}}
                        <div class="mutant-function">📍 Function: <code>{{.Mutant.Function}}</code></div>
                        {{end}}
                        <div class="mutant-description">{{.Mutant.Description}}</div>
                        {{if .KilledBy}}
                        <div class="mutant-function">🎯 Killed by: <code>{{.KilledBy}}</code></div>
                        {{end}}
                        {{if .CoveredBy}}
                        <div class="mutant-function">🧪 Covered by: <code>{{range $i, $t := .CoveredBy}}{{if $i}}, {{end}}{{$t}}{{end}}</code></div>
                        {{end}}
                        <div class="mutant-change">
                            <span class="original">{{.Mutant.Original}}</span> → <span class="mutated">{{.Mutant.Mutated}}</span>
                        </div>
                        {{if .Mutant.Context}}
                        <div class="mutant-context">
                            <h4>📝 Code Context</h4>
                            <pre><code>{{.Mutant.Context}}</code></pre>
                        </div>
                        {{end}}
                        {{if .TestOutput}}
                        <div class="test-execution">
                            <h4>🧪 Test Execution Details</h4>
                            <div class="test-summary">
                                <span class="test-stat">⏱️ {{.ExecutionTime}}ms</span>
                                <span class="test-stat">🏃 {{.TestsRun}} tests run</span>
                                {{if .TestsFailed}}<span class="test-stat failed">❌ {{.TestsFailed}} failed</span>{{end}}
                            </div>
                            <div class="test-details">
                                {{range .TestOutput}}
                                <div class="test-item {{.Status}}">
                                    <div class="test-name">{{.Name}}</div>
                                    <div class="test-info">
                                        <span class="test-package">{{.Package}}</span>
                                        <span class="test-status {{.Status}}">{{.Status}}</span>
                                        {{if .Duration}}<span class="test-duration">{{.Duration}}ms</span>{{end}}
                                    </div>
                                    {{if .Output}}
                                    <div class="test-output">{{.Output}}</div>
                                    {{end}}
                                </div>
                                {{end}}
                            </div>
                        </div>
                        {{end}}
                    </div>
                    {{end}}
                </div>
            </div>
        </div>
        
        <div class="footer">
            <div class="timestamp">
                Generated on {{.Timestamp.Format "2006-01-02 15:04:05 MST"}}
            </div>
            <a href="https://github.com/sivchari/gomu" class="gomu-badge">
                Powered by Gomu v{{.Version}}
            </a>
        </div>
    </div>
</body>
</html>`

// consoleSummary is the report of a run for its reader at the terminal: the
// score first, then only the counts that are not zero.
func consoleSummary(summary *Summary) string {
	stats := summary.Statistics

	var b strings.Builder

	b.WriteString("\nMutation Score: ")

	if stats.Tested() == 0 {
		b.WriteString(NoScoreText + "\n")
	} else {
		scored := stats.Tested()
		fmt.Fprintf(&b, "%.1f%% (%d of %s detected by the tests)\n", stats.Score, stats.Killed+stats.TimedOut, plural(scored, "mutant"))
	}

	counts := nonZero([]counted{
		{stats.Killed, "killed"},
		{stats.TimedOut, "timed out"},
		{stats.Survived, "survived"},
		{stats.NotCovered, "not covered by any test"},
	})
	if counts != "" {
		fmt.Fprintf(&b, "  %s\n", counts)
	}

	errorNoun := "errors"
	if stats.Errors == 1 {
		errorNoun = "error"
	}

	unscored := nonZero([]counted{{stats.NotViable, "that do not compile"}, {stats.Errors, errorNoun}})
	if unscored != "" {
		if stats.Errors > 0 {
			unscored += " (--output=json says why)"
		}

		fmt.Fprintf(&b, "  Not scored: %s\n", unscored)
	}

	fmt.Fprintf(&b, "  %s in %s", plural(summary.TotalMutants, "mutant"), plural(summary.ProcessedFiles, "file"))

	if summary.ReusedMutants > 0 {
		fmt.Fprintf(&b, ", %d reused from earlier runs", summary.ReusedMutants)
	}

	precision := time.Second
	if summary.Duration < 10*time.Second {
		precision = 100 * time.Millisecond
	}

	fmt.Fprintf(&b, ", took %v\n", summary.Duration.Round(precision))

	if n := len(summary.PackageFailures); n > 0 {
		fmt.Fprintf(&b, "  The score leaves out %d package(s) whose tests do not pass.\n", n)
	}

	return b.String()
}

type counted struct {
	n    int
	what string
}

// nonZero lists the counts that are not zero.
func nonZero(counts []counted) string {
	var parts []string

	for _, c := range counts {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.what))
		}
	}

	return strings.Join(parts, ", ")
}

func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}

	return fmt.Sprintf("%d %s", n, noun)
}

func percentage(part, total int) float64 {
	if total == 0 {
		return 0
	}

	return float64(part) / float64(total) * 100
}
