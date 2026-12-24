package analysis

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestNewInputHasher_DoesNotRunGit checks that listing the packages does not
// stamp them with the state of the repository: "git status" rewrites files of
// .git, which makes go's test cache forget the tests that read their directory.
func TestNewInputHasher_DoesNotRunGit(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for git is a shell script")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	writeModuleFile(t, filepath.Join(root, "go.mod"), "module example.com/v\n\ngo 1.22\n")
	writeModuleFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {}\n")
	writeModuleFile(t, filepath.Join(root, "main_test.go"), "package main\n\nimport \"testing\"\n\nfunc TestMain_(t *testing.T) {}\n")

	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}

	// A git that says it ran.
	bin, ran := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	//nolint:gosec // The script of the test has to be executable.
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$@\" >>"+ran+"\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	env := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if _, err := NewInputHasher(root, nil, env, ""); err != nil {
		t.Fatal(err)
	}

	if calls, err := os.ReadFile(ran); err == nil {
		t.Errorf("git was run:\n%s", calls)
	}
}
