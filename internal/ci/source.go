package ci

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
)

// Source says where the measured code and the run can be seen, for the links of
// the pull request comment. Each field may be empty, which leaves its link out.
type Source struct {
	// RepoURL is the address of the repository, such as
	// "https://github.com/owner/repo".
	RepoURL string
	// Commit is the head commit of the pull request.
	Commit string
	// RunURL is the address of the workflow run.
	RunURL string
}

var commitHash = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// SourceFromEnv returns the Source that the variables of GitHub Actions
// describe for repository, written "owner/name".
func SourceFromEnv(repository string) Source {
	source := Source{
		RepoURL: getEnv("GITHUB_SERVER_URL", "https://github.com") + "/" + repository,
		Commit:  headCommit(),
	}

	if id := os.Getenv("GITHUB_RUN_ID"); id != "" {
		source.RunURL = source.RepoURL + "/actions/runs/" + url.PathEscape(id)
	}

	return source
}

// headCommit returns the head commit of the pull request of the event, or else
// GITHUB_SHA, which on a pull request is its merge with the base branch.
func headCommit() string {
	// The names are GitHub's.
	var event struct {
		PullRequest struct {
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		} `json:"pull_request"` //nolint:tagliatelle
	}

	if data, err := os.ReadFile(os.Getenv("GITHUB_EVENT_PATH")); err == nil {
		if json.Unmarshal(data, &event, jsonopt.Read) == nil && commitHash.MatchString(event.PullRequest.Head.SHA) {
			return event.PullRequest.Head.SHA
		}
	}

	if sha := os.Getenv("GITHUB_SHA"); commitHash.MatchString(sha) {
		return sha
	}

	return ""
}

// lineLink returns the lines first to last of the file at path, relative to the
// repository root, as a link where the commit is known.
func (s Source) lineLink(path string, first, last int) string {
	label, anchor := fmt.Sprintf("L%d", first), fmt.Sprintf("#L%d", first)
	if last > first {
		label, anchor = fmt.Sprintf("L%d-L%d", first, last), fmt.Sprintf("#L%d-L%d", first, last)
	}

	if s.RepoURL == "" || s.Commit == "" {
		return label
	}

	segments := strings.Split(filepath.ToSlash(path), "/")
	for i := range segments {
		segments[i] = url.PathEscape(segments[i])
	}

	return fmt.Sprintf("[%s](%s/blob/%s/%s%s)", label, s.RepoURL, s.Commit, strings.Join(segments, "/"), anchor)
}

// repoPath returns path relative to the root of the git repository that holds
// it, or else as displayPath does.
func repoPath(path string) string {
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(path)
	}

	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			if rel, err := filepath.Rel(dir, path); err == nil {
				return filepath.ToSlash(rel)
			}
		}

		if dir == filepath.Dir(dir) {
			return filepath.ToSlash(displayPath(path))
		}
	}
}
