package ci

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/report"
)

// fakeComments serves the comments of a pull request and records the requests
// that change them.
func fakeComments(t *testing.T, comments []Comment, patchStatus int) (*GitHubIntegration, *[]string) {
	t.Helper()

	var changes []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			changes = append(changes, r.Method+" "+r.URL.Path)
		}

		switch r.Method {
		case http.MethodGet:
			page := comments
			if r.URL.Query().Get("page") == "2" {
				page = comments[min(commentsPerPage, len(comments)):]
			}

			page = page[:min(commentsPerPage, len(page))]
			_ = json.NewEncoder(w).Encode(page)
		case http.MethodPatch:
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), commentFooter) {
				t.Errorf("PATCH without the comment: %s", body)
			}

			w.WriteHeader(patchStatus)
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(server.Close)

	github := NewGitHubIntegration("token", "o/r", 5)
	github.apiBase = server.URL

	return github, &changes
}

func TestGitHubIntegration_CreatePRComment_OneComment(t *testing.T) {
	t.Parallel()

	own := "## " + commentTitle + "\n\n...\n---\n*" + commentFooter + "*"

	// The comment of gomu is behind a full page of others.
	many := make([]Comment, 0, commentsPerPage+1)
	for i := range commentsPerPage {
		many = append(many, Comment{ID: i + 1, Body: "talk"})
	}

	many = append(many, Comment{ID: 500, Body: own})

	tests := []struct {
		name        string
		comments    []Comment
		patchStatus int
		want        []string
	}{
		{
			name:     "first run",
			comments: []Comment{{ID: 1, Body: "> ## " + commentTitle + "\n> *" + commentFooter + "*\n\nwhy?"}},
			want:     []string{"POST /repos/o/r/issues/5/comments"},
		},
		{
			name:        "later run updates",
			comments:    []Comment{{ID: 7, Body: own}},
			patchStatus: http.StatusOK,
			want:        []string{"PATCH /repos/o/r/issues/comments/7"},
		},
		{
			name:        "extra comments are removed",
			comments:    []Comment{{ID: 7, Body: own}, {ID: 8, Body: "talk"}, {ID: 9, Body: own}},
			patchStatus: http.StatusOK,
			want:        []string{"PATCH /repos/o/r/issues/comments/7", "DELETE /repos/o/r/issues/comments/9"},
		},
		{
			name:        "on the second page",
			comments:    many,
			patchStatus: http.StatusOK,
			want:        []string{"PATCH /repos/o/r/issues/comments/500"},
		},
		{
			name:        "cannot be updated",
			comments:    []Comment{{ID: 7, Body: own}},
			patchStatus: http.StatusForbidden,
			want: []string{
				"PATCH /repos/o/r/issues/comments/7",
				"DELETE /repos/o/r/issues/comments/7",
				"POST /repos/o/r/issues/5/comments",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			github, changes := fakeComments(t, tt.comments, tt.patchStatus)

			if err := github.CreatePRComment(context.Background(), &report.Summary{}, &QualityGateResult{Pass: true}); err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(*changes, tt.want) {
				t.Errorf("requests = %q, want %q", *changes, tt.want)
			}
		})
	}
}

func TestIsMutationComment(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]bool{
		"## " + commentTitle + "\r\n\r\nrest":     true,
		"edited by hand\n*" + commentFooter + "*": true,
		"see the " + commentTitle + " above":      false,
		"> ## " + commentTitle:                    false,
		commentFooter + " is what it says":        false,
		"":                                        false,
	} {
		if got := isMutationComment(body); got != want {
			t.Errorf("isMutationComment(%q) = %t, want %t", body, got, want)
		}
	}
}
