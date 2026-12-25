package ci

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/report"
)

// pageOf returns the page of comments that query asks for, as GitHub does: it
// lists 100 at most, and page 0 is page 1.
func pageOf(comments []Comment, query url.Values) []Comment {
	const limit = 100

	perPage, err := strconv.Atoi(query.Get("per_page"))
	if err != nil {
		perPage = 30
	}

	perPage = min(perPage, limit)
	page, _ := strconv.Atoi(query.Get("page"))
	from := min((max(page, 1)-1)*perPage, len(comments))

	return comments[from:min(from+perPage, len(comments))]
}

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
			_ = json.NewEncoder(w).Encode(pageOf(comments, r.URL.Query()))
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

	// The other way round: it is on a full first page.
	early := append([]Comment{{ID: 600, Body: own}}, many[:100]...)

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
			name:        "on a full first page",
			comments:    early,
			patchStatus: http.StatusOK,
			want:        []string{"PATCH /repos/o/r/issues/comments/600"},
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

func TestGitHubIntegration_CreatePRComment_OtherSuccessStatus(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Neither is what GitHub answers to a comment that it created.
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("[]"))
		}
	}))
	t.Cleanup(server.Close)

	github := NewGitHubIntegration("token", "o/r", 5)
	github.apiBase = server.URL

	if err := github.CreatePRComment(context.Background(), &report.Summary{}, nil); err == nil {
		t.Error("a status other than created must be an error")
	}
}

func TestGitHubIntegration_deleteExistingMutationComments_Errors(t *testing.T) {
	t.Parallel()

	for _, fails := range []string{http.MethodGet, http.MethodDelete} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == fails {
				w.WriteHeader(http.StatusInternalServerError)

				return
			}

			_ = json.NewEncoder(w).Encode([]Comment{{ID: 1, Body: commentTitle}})
		}))

		github := NewGitHubIntegration("token", "o/r", 5)
		github.apiBase = server.URL

		if err := github.deleteExistingMutationComments(context.Background()); err == nil {
			t.Errorf("a failing %s must be an error", fails)
		}

		server.Close()
	}
}

func TestIsMutationComment(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]bool{
		"## " + commentTitle + "\r\n\r\nrest":     true,
		"edited by hand\n*" + commentFooter + "*": true,
		"\n\n## " + commentTitle:                  true,
		"text\n*" + commentFooter + "*\n\n":       true,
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
