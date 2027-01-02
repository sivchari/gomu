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
)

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
