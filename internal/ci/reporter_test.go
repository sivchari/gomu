package ci

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/report"
)

func TestReporter_Generate(t *testing.T) {
	tmpDir := t.TempDir()

	summary := &report.Summary{
		TotalMutants:  100,
		KilledMutants: 85,
		Files: map[string]*report.FileReport{
			"example.go": {
				FilePath:      "example.go",
				TotalMutants:  50,
				KilledMutants: 45,
				MutationScore: 90.0,
			},
		},
	}

	qualityGate := NewQualityGateEvaluator(true, 80.0)

	testCases := []struct {
		name         string
		format       string
		expectedFile string
		checkContent func(string) bool
	}{
		{
			name:         "JSON format",
			format:       "json",
			expectedFile: "mutation-report.json",
			checkContent: func(content string) bool {
				var result map[string]any

				return json.Unmarshal([]byte(content), &result) == nil
			},
		},
		{
			name:         "Console format",
			format:       "console",
			expectedFile: "",
			checkContent: func(_ string) bool {
				return true // Console output doesn't create a file
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			reporter := NewReporter(tmpDir, tc.format)

			err := reporter.Generate(summary, qualityGate)
			if err != nil {
				t.Fatalf("Failed to generate report: %v", err)
			}

			if tc.expectedFile != "" {
				reportPath := filepath.Join(tmpDir, tc.expectedFile)
				if _, err := os.Stat(reportPath); os.IsNotExist(err) {
					t.Errorf("Expected report file %s was not created", tc.expectedFile)

					return
				}

				content, err := os.ReadFile(reportPath)
				if err != nil {
					t.Fatalf("Failed to read report file: %v", err)
				}

				if !tc.checkContent(string(content)) {
					t.Errorf("Report content validation failed for format %s", tc.format)
				}
			}
		})
	}
}

func TestReporter_generateJSONReport(t *testing.T) {
	tmpDir := t.TempDir()
	reporter := NewReporter(tmpDir, "json")

	summary := &report.Summary{
		TotalMutants:  100,
		KilledMutants: 85,
		Files: map[string]*report.FileReport{
			"example.go": {
				FilePath:      "example.go",
				TotalMutants:  50,
				KilledMutants: 45,
				MutationScore: 90.0,
			},
		},
	}

	qualityResult := &QualityGateResult{
		Pass:          true,
		MutationScore: 85.0,
		Reason:        "Mutation score meets minimum threshold",
	}

	err := reporter.generateJSONReport(summary, qualityResult)
	if err != nil {
		t.Fatalf("Failed to generate JSON report: %v", err)
	}

	// Verify file was created
	reportPath := filepath.Join(tmpDir, "mutation-report.json")

	content, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("Failed to read JSON report: %v", err)
	}

	// Verify it's valid JSON
	var result map[string]any
	if err := json.Unmarshal(content, &result); err != nil {
		t.Fatalf("Generated JSON is invalid: %v", err)
	}

	// Check required fields
	if result["totalMutants"] != float64(100) {
		t.Errorf("Expected totalMutants=100, got %v", result["totalMutants"])
	}

	if result["killedMutants"] != float64(85) {
		t.Errorf("Expected killedMutants=85, got %v", result["killedMutants"])
	}

	if result["mutationScore"] != 85.0 {
		t.Errorf("Expected mutationScore=85.0, got %v", result["mutationScore"])
	}
}

// TestReporter_generateJSONReport_ActionKeys pins the top-level keys that action.yaml
// reads from mutation-report.json to populate its step outputs.
func TestReporter_generateJSONReport_ActionKeys(t *testing.T) {
	summary := &report.Summary{
		TotalMutants:  100,
		KilledMutants: 85,
		Statistics: report.Statistics{
			Killed:   85,
			Survived: 12,
			TimedOut: 3,
		},
	}

	tests := []struct {
		name          string
		qualityResult *QualityGateResult
		wantScore     float64
	}{
		{
			name:          "with quality gate",
			qualityResult: &QualityGateResult{Pass: true, MutationScore: 85.0, Reason: "ok"},
			wantScore:     85.0,
		},
		{
			name:          "without quality gate",
			qualityResult: nil,
			wantScore:     report.MutationScore(report.ScoreInput{Killed: 85, TimedOut: 3, Total: 100}),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()

			if err := NewReporter(tmpDir, "json").generateJSONReport(summary, tt.qualityResult); err != nil {
				t.Fatalf("generateJSONReport() error = %v", err)
			}

			content, err := os.ReadFile(filepath.Join(tmpDir, "mutation-report.json"))
			if err != nil {
				t.Fatalf("failed to read JSON report: %v", err)
			}

			var got map[string]any
			if err := json.Unmarshal(content, &got); err != nil {
				t.Fatalf("generated JSON is invalid: %v", err)
			}

			want := map[string]any{
				"mutationScore":   tt.wantScore,
				"totalMutants":    float64(100),
				"killedMutants":   float64(85),
				"survivedMutants": float64(12),
			}

			for key, wantValue := range want {
				if got[key] != wantValue {
					t.Errorf("%s = %v, want %v", key, got[key], wantValue)
				}
			}
		})
	}
}

func TestReporter_generateJSONReport_WithNilQualityGate(t *testing.T) {
	tmpDir := t.TempDir()
	reporter := NewReporter(tmpDir, "json")

	tests := []struct {
		name          string
		summary       *report.Summary
		expectedScore float64
	}{
		{
			name: "with mutants",
			summary: &report.Summary{
				TotalMutants:  100,
				KilledMutants: 75,
			},
			expectedScore: 75.0,
		},
		{
			name: "zero mutants",
			summary: &report.Summary{
				TotalMutants:  0,
				KilledMutants: 0,
			},
			expectedScore: 0.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Clean up previous test file if exists
			os.Remove(filepath.Join(tmpDir, "mutation-report.json"))

			err := reporter.generateJSONReport(tt.summary, nil)
			if err != nil {
				t.Fatalf("Failed to generate JSON report: %v", err)
			}

			// Verify file was created
			reportPath := filepath.Join(tmpDir, "mutation-report.json")

			content, err := os.ReadFile(reportPath)
			if err != nil {
				t.Fatalf("Failed to read JSON report: %v", err)
			}

			// Verify it's valid JSON
			var result map[string]any
			if err := json.Unmarshal(content, &result); err != nil {
				t.Fatalf("Generated JSON is invalid: %v", err)
			}

			// Check fields for nil quality gate
			if result["mutationScore"] != tt.expectedScore {
				t.Errorf("Expected mutationScore=%v, got %v", tt.expectedScore, result["mutationScore"])
			}

			if result["qualityGatePassed"] != "N/A" {
				t.Errorf("Expected qualityGatePassed=N/A, got %v", result["qualityGatePassed"])
			}

			if result["qualityGateReason"] != noQualityGateMessage {
				t.Errorf("Expected qualityGateReason=%s, got %v", noQualityGateMessage, result["qualityGateReason"])
			}
		})
	}
}

func TestReporter_Generate_InvalidFormat(t *testing.T) {
	tmpDir := t.TempDir()
	reporter := NewReporter(tmpDir, "invalid-format")

	summary := &report.Summary{
		TotalMutants:  100,
		KilledMutants: 85,
	}

	// Invalid format should default to JSON
	err := reporter.Generate(summary, nil)
	if err != nil {
		t.Fatalf("Failed to generate report: %v", err)
	}

	// Verify JSON file was created (default behavior)
	reportPath := filepath.Join(tmpDir, "mutation-report.json")
	if _, err := os.Stat(reportPath); os.IsNotExist(err) {
		t.Error("Expected JSON report file to be created for invalid format")
	}
}

func TestReporter_generateJSONReport_WriteError(t *testing.T) {
	// Use a directory that doesn't exist to trigger write error
	reporter := NewReporter("/nonexistent/path", "json")

	summary := &report.Summary{
		TotalMutants:  100,
		KilledMutants: 85,
	}

	err := reporter.generateJSONReport(summary, nil)
	if err == nil {
		t.Error("Expected error when writing to non-existent directory")
	}

	if !strings.Contains(err.Error(), "failed to write JSON report") {
		t.Errorf("Expected error to contain 'failed to write JSON report', got: %v", err)
	}
}
