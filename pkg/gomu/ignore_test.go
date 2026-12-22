package gomu

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// ignoredAgentSource is agentSource with the comparison of Below silenced.
const ignoredAgentSource = `package limit

// Below reports whether v is under max.
func Below(v, max int) bool {
	return v < max //gomu:ignore:conditional the boundary does not matter
}

// Double is not tested.
func Double(x int) int {
	return x * 2
}
`

func TestSurvivors_LeavesOutAMutantThatIsIgnoredSince(t *testing.T) {
	root := agentProject(t)
	survivor, notCovered, _ := storeOfFixture(t, root)

	writeFile(t, filepath.Join(root, "limit", "limit.go"), ignoredAgentSource)

	out, err := survivorsOf(t, root, "./...", "json")
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(out, survivor.ID) || !strings.Contains(out, notCovered.ID) {
		t.Errorf("want %s listed and %s not:\n%s", notCovered.ID, survivor.ID, out)
	}
}

func TestRunOnly_SaysThatAMutantIsIgnored(t *testing.T) {
	root := agentProject(t)
	survivor, _, _ := storeOfFixture(t, root)

	writeFile(t, filepath.Join(root, "limit", "limit.go"), ignoredAgentSource)

	out, err := runOnly(t, root, survivor.ID)
	if err == nil || !strings.Contains(err.Error(), "//gomu:ignore") {
		t.Errorf("run --only of an ignored mutant: err = %v, output %q", err, out)
	}
}

func TestRunDryRun_CountsWhatIsLeftOut(t *testing.T) {
	root := agentProject(t)

	writeFile(t, filepath.Join(root, "limit", "limit.go"), ignoredAgentSource+`
// Set reports whether s holds anything.
func Set(s string) bool {
	return s != ""
}
`)
	t.Chdir(root)

	opts := &RunOptions{DryRun: true, Workers: 1, Timeout: 5}

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}

	var runErr error

	out := captureStdout(t, func() { runErr = engine.Run(context.Background(), "./...", opts) })
	if runErr != nil {
		t.Fatal(runErr)
	}

	for _, want := range []string{
		"Left out: 1 mutant(s) that no test is worth writing for; --all-mutants keeps them\n",
		"Ignored: 3 mutant(s) by //gomu:ignore\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}
