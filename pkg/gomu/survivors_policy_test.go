package gomu

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

const (
	orderSource = `package order

// Less reports whether a is below b.
func Less(a, b int) bool {
	return a < b
}
`

	orderTest = `package order

import "testing"

func TestLess(t *testing.T) {
	if Less(2, 2) {
		t.Fatal("Less(2, 2)")
	}
}
`
)

// survivorOf returns the stored entry of order.go that survived with mutated.
func survivorOf(t *testing.T, root, mutated string) (results.Entry, bool) {
	t.Helper()

	for _, e := range entriesWithStatus(storedEntries(t, root), mutation.StatusSurvived) {
		if e.File == "order/order.go" && e.Mutated == mutated {
			return e, true
		}
	}

	return results.Entry{}, false
}

func TestRun_UnifiedMutationIDs(t *testing.T) {
	root := agentProject(t)
	writeProjectFile(t, root, "order/order.go", orderSource)
	writeProjectFile(t, root, "order/order_test.go", orderTest)

	// This v2 ID was recorded for the > replacement of Less before the candidate set changed.
	const legacyID = "6bc2ae592179"
	writeProjectFile(t, root, ".gomu/results.json", `{
		"version": 2,
		"allMutants": true,
		"entries": [{
			"id": "`+legacyID+`", "file": "order/order.go", "line": 5,
			"function": "Less", "mutator": "conditional", "original": "<", "mutated": ">",
			"status": "SURVIVED", "inputHash": "legacy"
		}]
	}`)

	text, err := survivorsOf(t, root, "./...", "text")
	if err != nil || !strings.Contains(text, legacyID) || !strings.Contains(text, "[stale]") ||
		!strings.Contains(text, "`gomu run`") {
		t.Fatalf("legacy survivors: %v\n%s", err, text)
	}

	text, err = runOnly(t, root, legacyID)
	if err == nil || !strings.Contains(err.Error(), "run `gomu run`") || strings.Contains(text, legacyID+" SURVIVED") {
		t.Fatalf("run --only for a legacy ID: %v\n%s", err, text)
	}

	run := runProject(t, root, &RunOptions{})
	requireOK(t, run)

	run = planProject(t, root)
	requireOK(t, run)

	for _, replacement := range []string{">", "false"} {
		entry, ok := survivorOf(t, root, replacement)
		if !ok {
			t.Fatalf("Less -> %s did not survive: %+v", replacement, storedEntries(t, root))
		}

		if entry.ID == legacyID {
			t.Errorf("Less -> %s retained the legacy ID", replacement)
		}

		if !slices.ContainsFunc(run.summary.Results, func(r mutation.Result) bool {
			return r.Mutant.ID == entry.ID && r.Reused && r.Status == mutation.StatusSurvived
		}) {
			t.Errorf("run did not reuse %s for Less -> %s", entry.ID, replacement)
		}

		data, err := survivorsOf(t, root, "./...", "json")
		if err != nil {
			t.Fatal(err)
		}

		var survivors []Survivor
		if err := json.Unmarshal([]byte(data), &survivors); err != nil {
			t.Fatal(err)
		}

		if !slices.ContainsFunc(survivors, func(s Survivor) bool {
			return s.ID == entry.ID && !s.Stale && s.Command == "gomu run --only "+entry.ID
		}) {
			t.Errorf("survivors lacks a current entry for %s:\n%s", entry.ID, data)
		}

		out, err := runOnly(t, root, entry.ID)
		if !errors.Is(err, ErrMutantsRemain) || !strings.Contains(out, entry.ID+" SURVIVED") {
			t.Errorf("run --only: %v\n%s", err, out)
		}
	}
}
