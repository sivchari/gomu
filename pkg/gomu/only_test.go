package gomu

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// runOnly runs the mutants with the given IDs of project and returns what
// gomu printed and the error of the run.
func runOnly(t *testing.T, project string, ids ...string) (string, error) {
	t.Helper()

	t.Chdir(t.TempDir())

	opts := &RunOptions{Workers: 2, Timeout: 60, Only: ids}

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}

	var runErr error

	out := captureStdout(t, func() { runErr = engine.Run(t.Context(), project+"/...", opts) })

	return out, runErr
}

// agentSurvivor runs gomu on project and returns the stored entries and the
// entry of the one mutant of Below that survives.
func agentSurvivor(t *testing.T, project string) (all []results.Entry, survivor results.Entry) {
	t.Helper()

	if run := runProject(t, project, &RunOptions{}); run.err != nil {
		t.Fatalf("run: %v\n%s", run.err, run.output)
	}

	all = storedEntries(t, project)

	survivors := entriesWithStatus(all, mutation.StatusSurvived)
	if len(survivors) != 1 || survivors[0].Mutated != "<=" {
		t.Fatalf("want the boundary mutant of Below to be the only survivor, got %+v", survivors)
	}

	return all, survivors[0]
}

// agentRun is what a full run of the agent fixture stored.
type agentRun struct {
	all      []results.Entry
	survivor results.Entry
}

// TestRunOnly_AfterAFullRun runs the fixture once and checks --only against
// what that run stored, each case on a copy of its own.
func TestRunOnly_AfterAFullRun(t *testing.T) {
	base := agentProject(t)

	var ran agentRun

	ran.all, ran.survivor = agentSurvivor(t, base)

	for _, tc := range []struct {
		name  string
		check func(t *testing.T, project string, ran agentRun)
	}{
		{"kills the mutant once a test catches it", checkOnlyKillsOnceCaught},
		{"reports a survivor and fails with ErrMutantsRemain", checkOnlyReportsASurvivor},
		{"runs several mutants and names each result", checkOnlyRunsSeveral},
		{"succeeds when all are killed", checkOnlyAllKilled},
		{"rejects an unknown ID", checkOnlyRejectsAnUnknownID},
		{"rejects a mutant that no longer exists", checkOnlyRejectsAGoneMutant},
		{"keeps the hashes of the stored entries", checkOnlyKeepsHashes},
		{"keeps what an updated verdict depends on", checkOnlyKeepsWhatTheVerdictDependsOn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, copyProject(t, base), ran)
		})
	}
}

func checkOnlyKillsOnceCaught(t *testing.T, project string, ran agentRun) {
	t.Helper()

	before, survivor := ran.all, ran.survivor

	testFile := filepath.Join(project, "limit", "limit_test.go")

	src, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(t, testFile, string(src)+agentBoundaryTest)

	out, err := runOnly(t, project, survivor.ID)
	if err != nil {
		t.Fatalf("run --only: %v\n%s", err, out)
	}

	if want := survivor.ID + " KILLED by TestBelowEqual"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}

	after := storedEntries(t, project)

	if len(after) != len(before) {
		t.Fatalf("the store holds %d entries, want the %d it held", len(after), len(before))
	}

	for i := range after {
		if after[i].ID == survivor.ID {
			if after[i].Status != mutation.StatusKilled || after[i].KilledBy != "TestBelowEqual" {
				t.Errorf("the entry of %s was not updated: %+v", survivor.ID, after[i])
			}

			continue
		}

		if !reflect.DeepEqual(after[i], before[i]) {
			t.Errorf("the entry of %s changed although it was not asked for:\nbefore %+v\nafter  %+v", after[i].ID, before[i], after[i])
		}
	}
}

func checkOnlyReportsASurvivor(t *testing.T, project string, ran agentRun) {
	t.Helper()

	survivor := ran.survivor

	out, err := runOnly(t, project, survivor.ID)
	if !errors.Is(err, ErrMutantsRemain) {
		t.Fatalf("err = %v, want ErrMutantsRemain", err)
	}

	if !strings.Contains(out, survivor.ID+" SURVIVED") {
		t.Errorf("output lacks the SURVIVED line:\n%s", out)
	}

	if strings.Contains(out, "Processing") || strings.Contains(out, "Engine:") {
		t.Errorf("the output carries the chatter of a full run:\n%s", out)
	}
}

func checkOnlyRunsSeveral(t *testing.T, project string, ran agentRun) {
	t.Helper()

	all, survivor := ran.all, ran.survivor

	notCovered := entriesWithStatus(all, mutation.StatusNotCovered)
	if len(notCovered) == 0 {
		t.Fatal("want Double's mutants to be NOT_COVERED")
	}

	out, err := runOnly(t, project, survivor.ID, notCovered[0].ID)
	if !errors.Is(err, ErrMutantsRemain) {
		t.Fatalf("err = %v, want ErrMutantsRemain", err)
	}

	for _, want := range []string{survivor.ID + " SURVIVED", notCovered[0].ID + " NOT_COVERED"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func checkOnlyAllKilled(t *testing.T, project string, ran agentRun) {
	t.Helper()

	all := ran.all

	killed := entriesWithStatus(all, mutation.StatusKilled)
	if len(killed) == 0 {
		t.Fatal("want at least one killed mutant")
	}

	out, err := runOnly(t, project, killed[0].ID)
	if err != nil {
		t.Fatalf("run --only: %v\n%s", err, out)
	}

	if !strings.Contains(out, killed[0].ID+" KILLED") {
		t.Errorf("output lacks the KILLED line:\n%s", out)
	}
}

func checkOnlyRejectsAnUnknownID(t *testing.T, project string, _ agentRun) {
	t.Helper()

	_, err := runOnly(t, project, "deadbeef0000")
	if err == nil || errors.Is(err, ErrMutantsRemain) {
		t.Fatalf("err = %v, want an error that is not ErrMutantsRemain", err)
	}

	if !strings.Contains(err.Error(), "deadbeef0000") {
		t.Errorf("the error does not name the ID: %v", err)
	}
}

func TestRunOnly_WithoutResultsSaysHowToCreateThem(t *testing.T) {
	project := agentProject(t)

	_, err := runOnly(t, project, "deadbeef0000")
	if err == nil {
		t.Fatal("want an error")
	}

	if !strings.Contains(err.Error(), "gomu run") {
		t.Errorf("the error does not say to run gomu first: %v", err)
	}
}

func checkOnlyRejectsAGoneMutant(t *testing.T, project string, ran agentRun) {
	t.Helper()

	survivor := ran.survivor

	writeFile(t, filepath.Join(project, "limit", "limit.go"), strings.Replace(agentSource, "v < max", "v > max", 1))

	_, err := runOnly(t, project, survivor.ID)
	if err == nil || errors.Is(err, ErrMutantsRemain) {
		t.Fatalf("err = %v, want an error that is not ErrMutantsRemain", err)
	}

	if !strings.Contains(err.Error(), survivor.ID) || !strings.Contains(err.Error(), "gomu run") {
		t.Errorf("the error should name the ID and say to run gomu: %v", err)
	}
}

func TestValidateOnly_RejectsOptionsThatContradictIt(t *testing.T) {
	for name, opts := range map[string]*RunOptions{
		"dry run":   {Only: []string{"a"}, DryRun: true},
		"ci mode":   {Only: []string{"a"}, CIMode: true},
		"threshold": {Only: []string{"a"}, ThresholdSet: true},
	} {
		if err := ValidateOnly(opts); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}

	if err := ValidateOnly(&RunOptions{Only: []string{"a"}}); err != nil {
		t.Errorf("--only alone: %v", err)
	}

	if err := ValidateOnly(&RunOptions{DryRun: true}); err != nil {
		t.Errorf("without --only: %v", err)
	}
}

func checkOnlyKeepsHashes(t *testing.T, project string, ran agentRun) {
	t.Helper()

	survivor := ran.survivor

	if _, err := runOnly(t, project, survivor.ID); !errors.Is(err, ErrMutantsRemain) {
		t.Fatalf("err = %v", err)
	}

	for _, e := range storedEntries(t, project) {
		if e.InputHash == "" {
			t.Errorf("%s has no input hash", e.ID)
		}
	}

	if _, err := os.Stat(filepath.Join(project, results.Dir, results.FileName)); err != nil {
		t.Fatal(err)
	}
}

func checkOnlyKeepsWhatTheVerdictDependsOn(t *testing.T, project string, ran agentRun) {
	t.Helper()

	survivor := ran.survivor

	if survivor.Scope != results.ScopeFunction || len(survivor.Functions) == 0 {
		t.Fatalf("the survivor of a run should follow functions: %+v", survivor)
	}

	testFile := filepath.Join(project, "limit", "limit_test.go")

	src, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(t, testFile, string(src)+agentBoundaryTest)

	if out, err := runOnly(t, project, survivor.ID); err != nil {
		t.Fatalf("run --only: %v\n%s", err, out)
	}

	var updated results.Entry

	for _, e := range storedEntries(t, project) {
		if e.ID == survivor.ID {
			updated = e
		}
	}

	if updated.Status != mutation.StatusKilled || updated.Scope != results.ScopeFunction {
		t.Fatalf("the updated entry follows no functions: %+v", updated)
	}

	if _, ok := updated.Functions["Below"]; !ok {
		t.Errorf("the function that holds the mutant is missing from Functions: %v", updated.Functions)
	}

	if updated.Tests == survivor.Tests || updated.Tests == "" {
		t.Errorf("Tests = %q, want the hash of the tests as they are now (was %q)", updated.Tests, survivor.Tests)
	}

	// A later run takes the verdict over instead of running the mutant.
	run := runProject(t, project, &RunOptions{})
	if run.err != nil {
		t.Fatalf("run: %v\n%s", run.err, run.output)
	}

	for _, r := range run.summary.Results {
		if r.Mutant.ID == survivor.ID && !r.Reused {
			t.Errorf("the mutant killed by --only was run again: %+v", r)
		}
	}
}

func TestOnlyLine_AMutantStoppedForItsMemorySaysSo(t *testing.T) {
	line := onlyLine("id", mutation.Result{Status: mutation.StatusTimedOut, Error: execution.ErrorMemoryLimit})
	if !strings.Contains(line, "TIMED_OUT") || !strings.Contains(line, "memory") || !strings.Contains(line, "no test failed") {
		t.Errorf("onlyLine = %q", line)
	}
}
