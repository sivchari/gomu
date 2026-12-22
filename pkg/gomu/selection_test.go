package gomu

import (
	"os/exec"
	"strings"
	"testing"
)

// gitProject makes patternProject a repository whose only commit is on branch,
// and returns a runner for git in it.
func gitProject(t *testing.T, branch string) (string, func(args ...string)) {
	t.Helper()

	root := patternProject(t)

	git := func(args ...string) {
		t.Helper()

		cmd := exec.Command("git", args...)
		cmd.Dir = root

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	git("init", "-q", "-b", branch)
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "Test")
	git("config", "commit.gpgsign", "false")
	git("add", ".")
	git("commit", "-q", "-m", "initial")

	return root, git
}

// assertMutates checks which of the three files of patternProject a dry run of
// an incremental run covers, and returns its output.
func assertMutates(t *testing.T, opts RunOptions, want ...string) string {
	t.Helper()

	opts.Incremental = true

	out, err := dryRunPaths(t, opts, "")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	for _, file := range []string{"lib/lib.go", "lib/sub/sub.go", "other/other.go"} {
		var wanted bool

		for _, w := range want {
			wanted = wanted || w == file
		}

		if got := strings.Contains(out, "\n"+file+" ("); got != wanted {
			t.Errorf("mutates %s = %v, want %v:\n%s", file, got, wanted, out)
		}
	}

	return out
}

func TestRun_FirstRunInARepositoryWhoseDefaultBranchIsMaster(t *testing.T) {
	root, git := gitProject(t, "master")
	git("checkout", "-q", "-b", "feature")
	writeProjectFile(t, root, "lib/lib.go", libSource+"// changed\n")
	git("commit", "-q", "-a", "-m", "change")

	out := assertMutates(t, RunOptions{}, "lib/lib.go")

	if !strings.Contains(out, "changed since master") {
		t.Errorf("output does not say what it compared with:\n%s", out)
	}
}

func TestRun_OutsideARepository(t *testing.T) {
	patternProject(t)

	out := assertMutates(t, RunOptions{}, "lib/lib.go", "lib/sub/sub.go", "other/other.go")

	if !strings.Contains(out, "Mutating everything: not a git repository\n") {
		t.Errorf("output does not say why everything runs:\n%s", out)
	}

	for _, opts := range []RunOptions{{BaseBranch: "main"}, {BaseSHA: "abc123"}} {
		opts.Incremental = true

		if _, err := dryRunPaths(t, opts, ""); err == nil || !strings.Contains(err.Error(), "not a git repository") {
			t.Errorf("%+v: err = %v, want a failure that says why", opts, err)
		}
	}
}

func TestRun_NothingChanged(t *testing.T) {
	all := []string{"lib/lib.go", "lib/sub/sub.go", "other/other.go"}

	t.Run("mutates everything on the default branch", func(t *testing.T) {
		gitProject(t, "main")

		// The second run is like the first: what is stored does not change
		// what a run covers, so an interrupted run can be resumed.
		for range 2 {
			out := assertMutates(t, RunOptions{}, all...)

			if !strings.Contains(out, "Mutating everything: nothing to mutate has changed since main\n") {
				t.Errorf("output does not say why everything runs:\n%s", out)
			}
		}
	})

	t.Run("mutates nothing against a named base", func(t *testing.T) {
		gitProject(t, "main")

		for _, opts := range []RunOptions{{BaseBranch: "main"}, {BaseSHA: "HEAD"}} {
			out := assertMutates(t, opts)

			if !strings.Contains(out, "no changes since "+opts.BaseBranch+opts.BaseSHA) {
				t.Errorf("output does not say there is nothing to do:\n%s", out)
			}
		}
	})
}

// A directory without Go files of its own says how to reach those below it.
func TestRun_APackagePatternWithNothingInIt(t *testing.T) {
	patternProject(t)

	out, err := dryRunPaths(t, RunOptions{}, ".")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if !strings.Contains(out, "./...") {
		t.Errorf("output does not point at ./...:\n%s", out)
	}
}
