package ci

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

func TestReporter_generateJSONReport_Document(t *testing.T) {
	t.Parallel()

	then := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)

	tests := []struct {
		name      string
		timestamp time.Time
		gate      *QualityGateResult
		passed    any
		reason    any
		score     any
	}{
		{name: "failed gate", timestamp: then, gate: &QualityGateResult{MutationScore: 10, Reason: "too low"}, passed: false, reason: "too low", score: 10.0},
		{name: "nothing tested", gate: &QualityGateResult{Pass: true, NoScore: true, Reason: "skipped"}, passed: true, reason: "skipped"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			summary := &report.Summary{
				Timestamp: tt.timestamp,
				Results:   []mutation.Result{{Status: mutation.StatusSurvived, Change: "changed."}},
			}

			dir := t.TempDir()
			if err := NewReporter(dir, "json").generateJSONReport(summary, tt.gate); err != nil {
				t.Fatal(err)
			}

			data, err := os.ReadFile(filepath.Join(dir, "mutation-report.json"))
			if err != nil {
				t.Fatal(err)
			}

			var got map[string]any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}

			score, hasScore := got["mutationScore"]
			if !hasScore || score != tt.score || got["qualityGatePassed"] != tt.passed || got["qualityGateReason"] != tt.reason {
				t.Errorf("score, passed, reason = %v, %v, %v", score, got["qualityGatePassed"], got["qualityGateReason"])
			}

			if results, _ := got["results"].([]any); len(results) != 1 {
				t.Errorf("results = %v", got["results"])
			}

			text, _ := got["timestamp"].(string)

			at, err := time.Parse(time.RFC3339, text)
			if err != nil || at.IsZero() || (!tt.timestamp.IsZero() && !at.Equal(tt.timestamp)) {
				t.Errorf("timestamp = %v, %v", got["timestamp"], err)
			}
		})
	}
}
