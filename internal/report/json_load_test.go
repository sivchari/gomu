package report_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
	"github.com/sivchari/gomu/internal/shard"
)

// "gomu merge" reads the report of a part back, here one that encoding/json
// wrote.
func TestLoadReport_ReadsFullSummary(t *testing.T) {
	t.Parallel()

	reports, err := shard.Load([]string{"testdata/json/full.golden"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if diff := cmp.Diff(report.FullSummary(), reports[0].Summary, cmpopts.IgnoreUnexported(mutation.Mutant{})); diff != "" {
		t.Errorf("summary (-want +got):\n%s", diff)
	}
}
