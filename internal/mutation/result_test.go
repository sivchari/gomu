package mutation

import (
	"encoding/json"
	"testing"

	jsonv2 "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
)

// Readers of mutation-report.json find the results by these names.
func TestResult_JSONNames(t *testing.T) {
	t.Parallel()

	data, err := jsonv2.Marshal(Result{Status: StatusSurvived, Change: "changed."}, jsonopt.Write)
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
