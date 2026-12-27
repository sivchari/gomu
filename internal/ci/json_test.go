package ci

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/report"
)

// The golden files were written with encoding/json: the action and scripts read
// this document, so its bytes do not change with the library.
func TestReporter_generateJSONReport_Bytes(t *testing.T) {
	t.Parallel()

	summary := func() *report.Summary {
		return &report.Summary{
			TotalFiles: 1, ProcessedFiles: 1, TotalMutants: 2, KilledMutants: 1, Duration: 1500 * time.Millisecond,
			Results: []mutation.Result{
				{Mutant: mutation.Mutant{ID: "1", FilePath: "b.go", Original: "<", Mutated: "&\u2028é"}, Status: mutation.StatusKilled},
				{Mutant: mutation.Mutant{ID: "2", FilePath: "a.go"}, Status: mutation.StatusSurvived},
			},
			Statistics: report.Statistics{
				Killed: 1, Survived: 1, Score: 50,
				MutationTypes: map[string]report.TypeStatistics{"b": {Total: 1}, "a": {Total: 1}, "c": {}},
			},
			Timestamp: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		}
	}

	for name, quality := range map[string]*QualityGateResult{
		"passed":  {Pass: true, MutationScore: 50, Reason: "<ok> & é"},
		"failed":  {},
		"noscore": {Pass: true, NoScore: true},
		"nogate":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			if err := NewReporter(dir, "json").generateJSONReport(summary(), quality); err != nil {
				t.Fatalf("generateJSONReport: %v", err)
			}

			data, err := os.ReadFile(filepath.Join(dir, "mutation-report.json"))
			if err != nil {
				t.Fatal(err)
			}

			assertGolden(t, "testdata/json/"+name+".golden", data)
		})
	}
}

func TestGitHubIntegration_sendComment_Bytes(t *testing.T) {
	t.Parallel()

	var got []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)

		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(server.Close)

	github := NewGitHubIntegration("token", "o/r", 5)
	comment := "<a> & \"b\" é 🧬 \u2028\u2029\n\t\x00"

	if err := github.sendComment(context.Background(), http.MethodPost, server.URL, comment, http.StatusCreated); err != nil {
		t.Fatalf("sendComment: %v", err)
	}

	want := `{"body":"\u003ca\u003e \u0026 \"b\" é 🧬 \u2028\u2029\n\t\u0000"}`
	if string(got) != want {
		t.Errorf("sent %s, want %s", got, want)
	}
}

// What GitHub sends is not gomu's: whatever encoding/json accepted in it, such
// as members that are unknown, repeated, in another case or not UTF-8, and
// bytes after the value, is accepted still.
func TestGitHubIntegration_ListPRComments_Tolerant(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[{"ID":7,"body":"first","user":{"a":1,"a":2},"Body":"x`+"\xff"+`y"}] trailing`)
	}))
	t.Cleanup(server.Close)

	github := NewGitHubIntegration("token", "o/r", 5)
	github.apiBase = server.URL

	got, err := github.ListPRComments(context.Background())
	if err != nil {
		t.Fatalf("ListPRComments: %v", err)
	}

	if want := []Comment{{ID: 7, Body: "x\ufffdy"}}; !slices.Equal(got, want) {
		t.Errorf("comments = %+v, want %+v", got, want)
	}
}

func TestSourceFromEnv_TolerantEvent(t *testing.T) {
	const (
		head  = "1111111111111111111111111111111111111111"
		merge = "2222222222222222222222222222222222222222"
	)

	for name, tc := range map[string]struct{ event, want string }{
		"unknown, repeated, other case, not UTF-8": {
			event: `{"action":"a` + "\xff" + `","x":1,"x":2,"Pull_Request":{"Head":{"sha":"` + head + `"},"number":1}}`,
			want:  head,
		},
		"bytes after the value": {event: `{"pull_request":{"head":{"sha":"` + head + `"}}} x`, want: merge},
		"cut off":               {event: `{"pull_request":{"head":{"sha":"` + head + `"}}`, want: merge},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "event.json")
			if err := os.WriteFile(path, []byte(tc.event), 0o600); err != nil {
				t.Fatal(err)
			}

			t.Setenv("GITHUB_EVENT_PATH", path)
			t.Setenv("GITHUB_SHA", merge)

			if got := SourceFromEnv("o/r").Commit; got != tc.want {
				t.Errorf("Commit = %q, want %q", got, tc.want)
			}
		})
	}
}
