package ci

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-json/jsontext"
	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/report"
)

// GitHubIntegration provides GitHub-specific CI integration.
type GitHubIntegration struct {
	token      string
	repository string
	prNumber   int
	client     *http.Client
	apiBase    string
	source     Source
}

// NewGitHubIntegration creates a new GitHub integration.
func NewGitHubIntegration(token, repository string, prNumber int) *GitHubIntegration {
	return &GitHubIntegration{
		token:      token,
		repository: repository,
		prNumber:   prNumber,
		client:     &http.Client{Timeout: 30 * time.Second},
		apiBase:    "https://api.github.com",
	}
}

var repositoryName = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9._-]+$`)

// GitHubFromEnv returns the pull request to publish to when gomu has a dedicated token.
func GitHubFromEnv() *GitHubIntegration {
	token := Token()
	config := LoadConfigFromEnv()
	repo := config.Repository
	_, name, _ := strings.Cut(repo, "/")

	if token == "" || config.PRNumber <= 0 || !repositoryName.MatchString(repo) || name == "." || name == ".." {
		return nil
	}

	github := NewGitHubIntegration(token, repo, config.PRNumber)
	github.SetSource(SourceFromEnv(repo))

	return github
}

// SetSource sets where the links of the comment point.
func (g *GitHubIntegration) SetSource(source Source) {
	g.source = source
}

// PRComment represents a GitHub PR comment.
type PRComment struct {
	Body string `json:"body"`
}

// Comment represents a GitHub comment response.
type Comment struct {
	ID   int    `json:"id"`
	Body string `json:"body"`
}

// commentsPerPage is the most comments GitHub lists at once.
const commentsPerPage = 100

// ListPRComments lists all comments on a pull request.
func (g *GitHubIntegration) ListPRComments(ctx context.Context) ([]Comment, error) {
	var all []Comment

	for page := 1; ; page++ {
		url := fmt.Sprintf("%s/repos/%s/issues/%d/comments?per_page=%d&page=%d",
			g.apiBase, g.repository, g.prNumber, commentsPerPage, page)

		comments, err := g.listPage(ctx, url)
		if err != nil {
			return nil, err
		}

		all = append(all, comments...)

		if len(comments) < commentsPerPage {
			return all, nil
		}
	}
}

func (g *GitHubIntegration) listPage(ctx context.Context, url string) ([]Comment, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "token "+g.token)
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to list comments: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)

		return nil, fmt.Errorf("failed to list comments: %s (status: %d)", string(body), resp.StatusCode)
	}

	var comments []Comment
	// One value is read, whatever follows it.
	if err := json.UnmarshalDecode(jsontext.NewDecoder(resp.Body, jsonopt.Read), &comments); err != nil {
		return nil, fmt.Errorf("failed to decode comments: %w", err)
	}

	return comments, nil
}

// DeletePRComment deletes a comment on a pull request.
func (g *GitHubIntegration) DeletePRComment(ctx context.Context, commentID int) error {
	url := fmt.Sprintf("%s/repos/%s/issues/comments/%d",
		g.apiBase, g.repository, commentID)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "token "+g.token)
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to delete comment: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)

		return fmt.Errorf("failed to delete comment: %s (status: %d)", string(body), resp.StatusCode)
	}

	return nil
}

// CreatePRComment writes the results into a comment on a pull request. The
// comment of an earlier run is updated, so that there is one however often the
// pull request is pushed to, and is replaced where it cannot be updated.
func (g *GitHubIntegration) CreatePRComment(ctx context.Context, summary *report.Summary, qualityResult *QualityGateResult) error {
	if g.prNumber == 0 || g.token == "" {
		return fmt.Errorf("missing required PR number or GitHub token")
	}

	comment := g.formatPRComment(summary, qualityResult)

	// Without the list a second comment may appear, which is better than none.
	existing, err := g.mutationComments(ctx)
	if err != nil {
		fmt.Printf("Warning: failed to look for an existing comment: %v\n", err)
	}

	if len(existing) > 0 {
		url := fmt.Sprintf("%s/repos/%s/issues/comments/%d", g.apiBase, g.repository, existing[0].ID)

		err := g.sendComment(ctx, http.MethodPatch, url, comment, http.StatusOK)
		if err == nil {
			for _, extra := range existing[1:] {
				if err := g.DeletePRComment(ctx, extra.ID); err != nil {
					fmt.Printf("Warning: failed to delete an extra comment: %v\n", err)
				}
			}

			return nil
		}

		fmt.Printf("Warning: failed to update the existing comment: %v\n", err)

		if err := g.deleteExistingMutationComments(ctx); err != nil {
			// Log error but don't fail the entire process
			fmt.Printf("Warning: failed to delete existing comments: %v\n", err)
		}
	}

	url := fmt.Sprintf("%s/repos/%s/issues/%d/comments",
		g.apiBase, g.repository, g.prNumber)

	if err := g.sendComment(ctx, http.MethodPost, url, comment, http.StatusCreated); err != nil {
		return fmt.Errorf("failed to create comment: %w", err)
	}

	return nil
}

// sendComment sends comment as the body of a request that succeeds with status.
func (g *GitHubIntegration) sendComment(ctx context.Context, method, url, comment string, status int) error {
	jsonData, err := json.Marshal(PRComment{Body: comment}, jsonopt.Write)
	if err != nil {
		return fmt.Errorf("failed to marshal comment: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "token "+g.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send comment: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != status {
		body, _ := io.ReadAll(resp.Body)

		return fmt.Errorf("%s (status: %d)", string(body), resp.StatusCode)
	}

	return nil
}

const (
	commentTitle  = "🧬 Mutation Testing Results"
	commentFooter = "Generated by gomu mutation testing"
)

// isMutationComment reports whether body is a comment of gomu, rather than one
// that mentions or quotes it: it starts with the title or ends with the footer.
func isMutationComment(body string) bool {
	body = strings.TrimSpace(body)
	first, _, _ := strings.Cut(body, "\n")
	last := body[strings.LastIndex(body, "\n")+1:]

	return strings.HasPrefix(strings.TrimLeft(first, "# "), commentTitle) ||
		strings.Trim(last, "*") == commentFooter
}

// mutationComments returns the comments of gomu on the pull request, the oldest
// first.
func (g *GitHubIntegration) mutationComments(ctx context.Context) ([]Comment, error) {
	comments, err := g.ListPRComments(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list comments: %w", err)
	}

	return slices.DeleteFunc(comments, func(c Comment) bool { return !isMutationComment(c.Body) }), nil
}

// deleteExistingMutationComments deletes any existing mutation testing comments.
func (g *GitHubIntegration) deleteExistingMutationComments(ctx context.Context) error {
	comments, err := g.mutationComments(ctx)
	if err != nil {
		return err
	}

	for _, comment := range comments {
		if err := g.DeletePRComment(ctx, comment.ID); err != nil {
			return fmt.Errorf("failed to delete comment %d: %w", comment.ID, err)
		}
	}

	return nil
}

// sortedFiles returns files ordered by path so callers get deterministic
// output instead of Go's randomized map iteration order.
func sortedFiles(files map[string]*report.FileReport) []*report.FileReport {
	sorted := make([]*report.FileReport, 0, len(files))

	for _, path := range slices.Sorted(maps.Keys(files)) {
		sorted = append(sorted, files[path])
	}

	return sorted
}

// displayPath returns path relative to the working directory, or path itself
// when it is already relative or lies outside the working directory.
func displayPath(path string) string {
	if !filepath.IsAbs(path) {
		return path
	}

	wd, err := os.Getwd()
	if err != nil {
		return path
	}

	rel, err := filepath.Rel(wd, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}

	return rel
}

// formatPRComment formats the mutation testing results for PR comment.
func (g *GitHubIntegration) formatPRComment(summary *report.Summary, qualityResult *QualityGateResult) string {
	var buf strings.Builder

	buf.WriteString("## " + commentTitle + "\n\n")

	files := sortedFiles(summary.Files)

	actualTotalMutants := 0
	actualKilledMutants := 0
	actualNotViable := 0
	actualErrors := 0
	actualTimedOut := 0

	// If Files is not empty, calculate from file reports
	if len(summary.Files) > 0 {
		for _, fileReport := range files {
			actualTotalMutants += fileReport.TotalMutants
			actualKilledMutants += fileReport.KilledMutants
			actualNotViable += fileReport.NotViable
			actualErrors += fileReport.Errors
			actualTimedOut += fileReport.TimedOut
		}
	} else {
		// Fallback to summary totals if Files is empty
		actualTotalMutants = summary.TotalMutants
		actualKilledMutants = summary.KilledMutants
		actualNotViable = summary.Statistics.NotViable
		actualErrors = summary.Statistics.Errors
		actualTimedOut = summary.Statistics.TimedOut
	}

	mutationScore := report.MutationScore(report.ScoreInput{
		Killed:    actualKilledMutants,
		TimedOut:  actualTimedOut,
		Total:     actualTotalMutants,
		NotViable: actualNotViable,
		Errors:    actualErrors,
	})
	noScore := actualTotalMutants <= actualNotViable+actualErrors

	if qualityResult != nil {
		mutationScore, noScore = qualityResult.MutationScore, qualityResult.NoScore

		switch {
		case qualityResult.Pass && qualityResult.NoScore:
			buf.WriteString("**Quality Gate: SKIPPED**\n\n")
		case qualityResult.Pass:
			buf.WriteString("✅ **Quality Gate: PASSED**\n\n")
		default:
			buf.WriteString("❌ **Quality Gate: FAILED**\n\n")
			fmt.Fprintf(&buf, "**Failure Reason:** %s\n\n", qualityResult.Reason)
		}
	}

	if noScore {
		fmt.Fprintf(&buf, "**Overall Mutation Score:** %s\n", report.NoScoreText)
	} else {
		fmt.Fprintf(&buf, "**Overall Mutation Score:** %.1f%% (%s)\n", mutationScore, report.ScoreFormula)
	}

	fmt.Fprintf(&buf, "**Total Mutants:** %d\n", actualTotalMutants)
	fmt.Fprintf(&buf, "**Not viable:** %d\n", actualNotViable)
	fmt.Fprintf(&buf, "**Errors:** %d\n", actualErrors)
	fmt.Fprintf(&buf, "**Killed:** %d\n", actualKilledMutants)

	if summary.Statistics.Survived > 0 {
		fmt.Fprintf(&buf, "**Survived:** %d\n", summary.Statistics.Survived)
	}

	if summary != nil && summary.Statistics.NotCovered > 0 {
		fmt.Fprintf(&buf, "**Not covered:** %d (no test runs the mutated code; they count against the score)\n", summary.Statistics.NotCovered)
	}

	fmt.Fprintf(&buf, "**Timed out:** %d\n", actualTimedOut)
	buf.WriteString("\n")

	table := filesTable(files)

	footer := "---\n*" + commentFooter + "*"

	u := collectUndetected(summary.Results)
	buf.WriteString(u.section(g.source, maxCommentBytes-buf.Len()-len(table)-len(footer)))

	buf.WriteString(table)
	buf.WriteString(footer)

	return buf.String()
}

const (
	// maxCommentBytes keeps the comment under the 65536 characters that GitHub
	// accepts. Counting bytes is never less than counting characters.
	maxCommentBytes = 65000
	// foldedRows is the number of rows from which the table of files is folded,
	// and maxRows the number of files it holds at most.
	foldedRows = 15
	maxRows    = 50
)

// filesTable returns the table of the files that have mutants. Where there are
// too many, it keeps the ones with the most mutants the tests did not catch.
func filesTable(files []*report.FileReport) string {
	// Files with no mutations are likely ignored by .gomuignore.
	rows := slices.DeleteFunc(slices.Clone(files), func(f *report.FileReport) bool { return f.TotalMutants == 0 })
	if len(rows) == 0 {
		return "No files analyzed.\n\n"
	}

	left := len(rows) - maxRows
	if left > 0 {
		slices.SortStableFunc(rows, func(a, b *report.FileReport) int {
			return cmp.Compare(b.Survived+b.NotCovered, a.Survived+a.NotCovered)
		})

		rows = rows[:maxRows]

		slices.SortFunc(rows, func(a, b *report.FileReport) int { return strings.Compare(a.FilePath, b.FilePath) })
	}

	var buf strings.Builder

	buf.WriteString("### Files with Mutations\n\n")

	if len(rows) > foldedRows {
		fmt.Fprintf(&buf, "<details>\n<summary>Scores of %s</summary>\n\n", countFiles(len(rows)))
	}

	buf.WriteString("| File | Score | Mutants | Killed | Timed Out | Not Viable | Errors | Survived | Not Covered |\n")
	buf.WriteString("|------|-------|---------|--------|-----------|------------|--------|----------|-------------|\n")

	for _, f := range rows {
		fmt.Fprintf(&buf, "| %s | %s | %d | %d | %d | %d | %d | %d | %d |\n",
			tableCell(displayPath(f.FilePath)),
			fileScoreText(f),
			f.TotalMutants,
			f.KilledMutants,
			f.TimedOut,
			f.NotViable,
			f.Errors,
			f.Survived,
			f.NotCovered,
		)
	}

	if left > 0 {
		fmt.Fprintf(&buf, "\nThe %d files with the fewest undetected mutants are not in the table.\n", left)
	}

	if len(rows) > foldedRows {
		buf.WriteString("\n</details>\n")
	}

	buf.WriteString("\n")

	return buf.String()
}

// fileScoreText formats a file's score when it has a tested mutant.
func fileScoreText(file *report.FileReport) string {
	if file.TotalMutants > 0 && file.Errors+file.NotViable == file.TotalMutants {
		return "n/a"
	}

	return fmt.Sprintf("%.1f%%", file.MutationScore)
}

var plainPath = regexp.MustCompile(`^[\w./\\-]+$`)

// tableCell returns path as a cell of a Markdown table, as it is unless it has
// characters that Markdown could read as something else.
func tableCell(path string) string {
	if plainPath.MatchString(path) {
		return path
	}

	// A pipe ends a cell even in a code span.
	return strings.ReplaceAll(report.CodeSpan(path), "|", `\|`)
}
