package report

import "github.com/sivchari/gomu/internal/mutation"

// Document is the content of mutation-report.json: the summary of a run, with
// the numbers that scripts read repeated at the top level.
type Document struct {
	Summary

	// MutationScore is null when nothing was tested.
	MutationScore   *float64 `json:"mutationScore"`
	SurvivedMutants int      `json:"survivedMutants"`
	// QualityGatePassed and QualityGateReason describe the requested quality gate.
	QualityGatePassed *bool  `json:"qualityGatePassed,omitempty"`
	QualityGateReason string `json:"qualityGateReason,omitempty"`
}

// NewDocument returns the document of summary, whose Statistics must be set.
// The reports per file are made from the results when summary has none.
func NewDocument(summary *Summary) Document {
	doc := Document{Summary: *summary, SurvivedMutants: summary.Statistics.Survived}

	if gate := summary.Gate; gate != nil {
		doc.QualityGatePassed, doc.QualityGateReason = &gate.Passed, gate.Reason
	}

	if doc.Files == nil {
		doc.Files = FileReports(summary.Results)
	}

	if summary.Statistics.Tested() > 0 {
		score := summary.Statistics.Score
		doc.MutationScore = &score
	}

	return doc
}

// FileReports counts the results of each file, keyed by the path of the file.
func FileReports(results []mutation.Result) map[string]*FileReport {
	files := make(map[string]*FileReport)

	for _, result := range results {
		path := result.Mutant.FilePath

		file, ok := files[path]
		if !ok {
			file = &FileReport{FilePath: path}
			files[path] = file
		}

		file.TotalMutants++

		switch result.Status {
		case mutation.StatusKilled:
			file.KilledMutants++
		case mutation.StatusSurvived:
			file.Survived++
		case mutation.StatusNotCovered:
			file.NotCovered++
		case mutation.StatusTimedOut:
			file.TimedOut++
		case mutation.StatusError:
			file.Errors++
		case mutation.StatusNotViable:
			file.NotViable++
		}
	}

	for _, file := range files {
		file.MutationScore = MutationScore(ScoreInput{
			Killed:    file.KilledMutants,
			TimedOut:  file.TimedOut,
			Total:     file.TotalMutants,
			NotViable: file.NotViable,
			Errors:    file.Errors,
		})
	}

	return files
}
