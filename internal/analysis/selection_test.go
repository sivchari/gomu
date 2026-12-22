package analysis

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// selectIn returns the files a run in dir covers when comparing with branch or
// sha, and how they were chosen. Both empty means nothing was named.
func selectIn(t *testing.T, dir, branch, sha string) ([]string, Selection, error) {
	t.Helper()

	a, err := NewIncrementalAnalyzer(dir, true, branch)
	if err != nil {
		t.Fatal(err)
	}

	a.SetBaseSHA(sha)

	files, err := a.GetFilesNeedingUpdate()

	return relFiles(dir, files), a.Selection(), err
}

// sourceRepo makes a repository on branch with the files a.go and b.go.
func sourceRepo(t *testing.T, branch string) (string, func(args ...string)) {
	t.Helper()

	dir := writeTree(t, map[string]string{"go.mod": "module example.com/m\n\ngo 1.22\n"})
	git := initUnsignedRepo(t, dir)
	git("symbolic-ref", "HEAD", "refs/heads/"+branch)
	commitFiles(t, dir, git, map[string]string{"a.go": "package m\n", "b.go": "package m\n"})

	return dir, git
}

// cloneRepo clones src and returns the clone and a runner for git in it.
func cloneRepo(t *testing.T, src string, args ...string) (string, func(args ...string)) {
	t.Helper()

	dir := filepath.Join(writeTree(t, nil), "clone")
	run := newTestGitRunner(t, src)
	run(slices.Concat([]string{"clone", "-q"}, args, []string{"file://" + src, dir})...)

	git := newTestGitRunner(t, dir)
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "Test")
	git("config", "commit.gpgsign", "false")

	return dir, git
}

func assertSelection(t *testing.T, dir, branch, wantBase string, want []string) {
	t.Helper()

	files, sel, err := selectIn(t, dir, branch, "")
	if err != nil {
		t.Fatalf("select: %v", err)
	}

	if sel.Base != wantBase || !slices.Equal(files, want) {
		t.Errorf("base %q, files %v; want base %q, files %v (note %q)", sel.Base, files, wantBase, want, sel.Note)
	}
}

func TestSelection_DetectsTheDefaultBranch(t *testing.T) {
	change := map[string]string{"a.go": "package m // changed\n"}

	t.Run("origin HEAD of a clone", func(t *testing.T) {
		src, _ := sourceRepo(t, "trunk")
		dir, git := cloneRepo(t, src)
		git("checkout", "-q", "-b", "feature")
		commitFiles(t, dir, git, change)

		assertSelection(t, dir, "", "origin/trunk", []string{"a.go"})
	})

	t.Run("local master", func(t *testing.T) {
		dir, git := sourceRepo(t, "master")
		git("checkout", "-q", "-b", "feature")
		commitFiles(t, dir, git, change)

		assertSelection(t, dir, "", "master", []string{"a.go"})
	})

	t.Run("main before master", func(t *testing.T) {
		dir, git := sourceRepo(t, "master")
		git("checkout", "-q", "-b", "main")
		commitFiles(t, dir, git, map[string]string{"b.go": "package m // on main\n"})
		git("checkout", "-q", "-b", "feature")
		commitFiles(t, dir, git, change)

		assertSelection(t, dir, "", "main", []string{"a.go"})
		assertSelection(t, dir, "master", "master", []string{"a.go", "b.go"})
	})

	t.Run("a named branch that only the remote has", func(t *testing.T) {
		src, srcGit := sourceRepo(t, "main")
		srcGit("branch", "release")

		dir, git := cloneRepo(t, src)
		git("checkout", "-q", "-b", "feature")
		commitFiles(t, dir, git, change)

		assertSelection(t, dir, "release", "origin/release", []string{"a.go"})
	})
}

func TestSelection_WithoutAComparisonMutatesEverything(t *testing.T) {
	everything := []string{"a.go", "b.go"}

	noRepository := func(t *testing.T) string {
		t.Helper()

		return writeTree(t, map[string]string{"a.go": "package m\n", "b.go": "package m\n"})
	}

	noDefaultBranch := func(t *testing.T) string {
		t.Helper()

		dir, _ := sourceRepo(t, "trunk")

		return dir
	}

	noCommit := func(t *testing.T) string {
		t.Helper()

		dir := noRepository(t)
		initUnsignedRepo(t, dir)

		return dir
	}

	shallow := func(t *testing.T) string {
		t.Helper()

		src, git := sourceRepo(t, "master")
		git("checkout", "-q", "-b", "feature")
		commitFiles(t, src, git, map[string]string{"a.go": "package m // one\n"})
		git("checkout", "-q", "master")
		commitFiles(t, src, git, map[string]string{"b.go": "package m // two\n"})

		dir, clone := cloneRepo(t, src, "--depth=1", "--branch=feature")
		clone("fetch", "-q", "--depth=1", "origin", "master:refs/remotes/origin/master")

		return dir
	}

	tests := []struct {
		name  string
		setup func(t *testing.T) string
		// note is what the one-line explanation says, and advice what the
		// error says when a base was named.
		note, advice string
	}{
		{"no repository", noRepository, "not a git repository", "without --base-branch"},
		{"no default branch", noDefaultBranch, "no default branch", "--base-branch"},
		{"no commit yet", noCommit, "no default branch", "--base-branch"},
		{"shallow clone", shallow, "shallow", "--unshallow"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := tt.setup(t)

			files, sel, err := selectIn(t, dir, "", "")
			if err != nil {
				t.Fatalf("select: %v", err)
			}

			if !sel.All || !slices.Equal(files, everything) {
				t.Errorf("All = %v, files = %v, want everything", sel.All, files)
			}

			if !strings.Contains(sel.Note, tt.note) || strings.Contains(sel.Note, "\n") {
				t.Errorf("note = %q, want one line with %q", sel.Note, tt.note)
			}

			branch := "main"
			if tt.name == "shallow clone" {
				branch = "master"
			}

			if _, _, err := selectIn(t, dir, branch, ""); err == nil || !strings.Contains(err.Error(), tt.advice) {
				t.Errorf("with --base-branch: err = %v, want one with %q", err, tt.advice)
			}
		})
	}
}

func TestSelection_AMissingBaseSHASaysHowToGetIt(t *testing.T) {
	dir, _ := sourceRepo(t, "main")

	const sha = "0000000000000000000000000000000000000bad"

	if _, _, err := selectIn(t, dir, "", sha); err == nil || !strings.Contains(err.Error(), "git fetch --depth=1 origin "+sha) {
		t.Errorf("err = %v, want one that says how to fetch the commit", err)
	}
}

// Comparing with a branch looks at the working tree, which is what the tests
// run on; comparing with a base SHA looks at commits only.
func TestSelection_UncommittedChanges(t *testing.T) {
	dir, git := sourceRepo(t, "main")
	writeInto(t, dir, map[string]string{"sub/staged.go": "package sub\n", "sub/kept.go": "package sub\n"})
	commitFiles(t, dir, git, map[string]string{".gitignore": "ignored.go\n"})

	sha := headSHA(t, dir)

	writeInto(t, dir, map[string]string{"a.go": "package m // edited\n", "sub/staged.go": "package sub // staged\n"})
	git("add", "sub/staged.go")
	writeInto(t, dir, map[string]string{"new.go": "package m\n", "ünïcode.go": "package m\n", "ignored.go": "package m\n"})

	want := []string{"a.go", "new.go", "sub/staged.go", "ünïcode.go"}

	for _, branch := range []string{"", "main"} {
		assertSelection(t, dir, branch, "main", want)
	}

	files, _, err := selectIn(t, dir, "", sha)
	if err != nil {
		t.Fatal(err)
	}

	if len(files) != 0 {
		t.Errorf("with a base SHA, files = %v, want only committed changes", files)
	}

	// From a subdirectory, only what lies below it.
	assertSelection(t, filepath.Join(dir, "sub"), "", "main", []string{"staged.go"})
}

// A change to the tests of a package changes what they catch, so it selects
// the package.
func TestSelection_AChangedTestFileSelectsItsPackage(t *testing.T) {
	dir, git := sourceRepo(t, "main")
	commitFiles(t, dir, git, map[string]string{
		"sub/s.go":      "package sub\n",
		"sub/t.go":      "package sub\n",
		"sub/s_test.go": "package sub\n",
		"sub/gen.go":    "// Code generated by hand. DO NOT EDIT.\n\npackage sub\n",
		"e2e/e_test.go": "package e2e\n",
		"other/o.go":    "package other\n",
	})

	git("checkout", "-q", "-b", "feature")

	want := []string{"sub/s.go", "sub/t.go"}

	changes := []struct {
		name string
		make func()
	}{
		{"edited", func() { writeInto(t, dir, map[string]string{"sub/s_test.go": "package sub // edited\n"}) }},
		{"removed", func() { git("rm", "-q", "-f", "sub/s_test.go") }},
		{"added", func() { writeInto(t, dir, map[string]string{"sub/new_test.go": "package sub_test\n"}) }},
	}

	for _, change := range changes {
		git("checkout", "-q", "-f", "HEAD", "--", ".")
		change.make()

		files, _, err := selectIn(t, dir, "main", "")
		if err != nil {
			t.Fatalf("%s: %v", change.name, err)
		}

		if !slices.Equal(files, want) {
			t.Errorf("%s test file: files = %v, want %v", change.name, files, want)
		}
	}

	// Committed, with a base SHA, together with a change in the same package:
	// each file is listed once.
	sha := headSHA(t, dir)

	commitFiles(t, dir, git, map[string]string{"sub/s.go": "package sub // edited\n", "sub/s_test.go": "package sub // again\n"})

	files, _, err := selectIn(t, dir, "", sha)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(files, want) {
		t.Errorf("with a base SHA: files = %v, want %v", files, want)
	}
}
