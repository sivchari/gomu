package execution

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/schemata"
)

// recordsCoverage reports whether the test flags allow recording the whole suite.
func recordsCoverage(args []string) bool {
	for _, name := range []string{"run", "skip", "fuzz", "bench", "list"} {
		if buildflags.HasTestFlag(args, name) {
			return false
		}
	}

	return true
}

// recordCoverage records which sites the whole suite reaches without a mutant.
// A failed recording cannot establish that a site was not reached.
func (r *run) recordCoverage(g *pkgRun, plan *builtPlan) *schemata.Record {
	if r.ctx.Err() != nil {
		return nil
	}

	file := filepath.Join(g.stageDir, "record_all")

	res := r.runBinary(PhaseRecord, binaryRun{
		bin:     plan.bin,
		dir:     g.dir,
		args:    r.testBinArgs,
		record:  plan.rewritten.RecordValue(file),
		timeout: time.Duration(r.timeout) * time.Second,
		memory:  plan.memory,
	})
	if res.Status != mutation.StatusSurvived {
		return nil
	}

	rec, err := schemata.ReadRecord(file)
	if err != nil {
		return nil
	}

	return rec
}

// uncoveredFunctions returns the recorded functions that could affect whether
// the tests reach the mutant, including the function that holds it. Nil means
// the package's functions were not tracked.
func uncoveredFunctions(plan *schemata.Plan, rec *schemata.Record, own string) []string {
	if len(plan.Funcs) == 0 {
		return nil
	}

	names := []string{}

	for i, name := range plan.Funcs {
		if name == own || rec.Passed(plan.FuncFirst+i) {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return names
}

// coveredBy returns each test identified at the site in the full baseline.
func coveredBy(rec *schemata.Record, key int) []string {
	return slices.Sorted(maps.Keys(rec.Units[key]))
}

// failedTest matches the line a test binary prints for a top-level test that
// failed, with or without -test.v.
var failedTest = regexp.MustCompile(`(?m)^--- FAIL: (\S+)`)
