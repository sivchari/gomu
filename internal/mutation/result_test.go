package mutation

import (
	"encoding/json"
	"testing"
)

// Readers of mutation-report.json find the results by these names.
func TestResult_JSONNames(t *testing.T) {
	t.Parallel()

	data, err := json.Marshal(Result{Status: StatusSurvived, Change: "changed."})
	if err != nil {
		t.Fatal(err)
	}

	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	if _, ok := got["mutant"]; !ok || got["status"] != "SURVIVED" || got["change"] != "changed." {
		t.Errorf("JSON = %s", data)
	}
}
