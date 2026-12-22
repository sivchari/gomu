package analysis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// baseError says why the changed files cannot be told, and what to do about it
// when the user asked for the comparison.
type baseError struct{ reason, advice string }

func (e *baseError) Error() string { return e.reason + "; " + e.advice }

// MergeBase returns the branch HEAD is compared with and the commit the two
// share. With an empty branch that is the default branch: what origin/HEAD
// names, else main, else master. A named branch that only origin has is taken
// from there.
func (g *GitIntegration) MergeBase(branch string) (name, commit string, err error) {
	if _, err := g.output("rev-parse", "--git-dir"); err != nil {
		return "", "", &baseError{fmt.Sprintf("git cannot be used here (%v)", err), "run without --base-branch to mutate everything"}
	}

	for _, candidate := range g.baseCandidates(branch) {
		if !g.hasCommit(candidate) {
			continue
		}

		commit, err := g.output("merge-base", "HEAD", candidate)
		if err == nil {
			return candidate, commit, nil
		}

		if shallow, _ := g.output("rev-parse", "--is-shallow-repository"); shallow == "true" {
			return "", "", &baseError{
				"this shallow clone lacks the history shared with " + candidate,
				"fetch it with \"git fetch --unshallow\", or pass --base-sha with a fetched commit",
			}
		}

		return "", "", &baseError{"HEAD and " + candidate + " share no history", "name another branch with --base-branch"}
	}

	if branch == "" {
		return "", "", &baseError{"no default branch found (tried origin/HEAD, main and master)", "name one with --base-branch"}
	}

	return "", "", &baseError{
		fmt.Sprintf("base branch %q not found", branch),
		fmt.Sprintf("fetch it (git fetch origin %s:%s) or name another with --base-branch", branch, branch),
	}
}

// baseCandidates returns the revisions that can stand for branch, best first.
func (g *GitIntegration) baseCandidates(branch string) []string {
	if branch != "" {
		return []string{branch, "origin/" + branch}
	}

	candidates := []string{"main", "origin/main", "master", "origin/master"}

	if head, err := g.output("symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		candidates = append([]string{head}, candidates...)
	}

	return candidates
}

// hasCommit reports whether rev names a commit of the repository.
func (g *GitIntegration) hasCommit(rev string) bool {
	_, err := g.output("rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")

	return err == nil
}

// output runs git in the work directory and returns what it prints, without
// the surrounding white space. The error carries what git said.
func (g *GitIntegration) output(args ...string) (string, error) {
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = g.workDir

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		if said, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); said != "" {
			err = errors.New(said)
		}

		return "", fmt.Errorf("git %s: %w", args[0], err)
	}

	return strings.TrimSpace(string(out)), nil
}
