package ci

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSourceFromEnv(t *testing.T) {
	const (
		head  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		merge = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)

	tests := []struct {
		name               string
		event, sha, server string
		runID              string
		want               Source
	}{
		{
			name:  "pull request",
			event: `{"pull_request":{"head":{"sha":"` + head + `"}}}`,
			sha:   merge,
			runID: "7",
			want:  Source{RepoURL: "https://github.com/o/r", Commit: head, RunURL: "https://github.com/o/r/actions/runs/7"},
		},
		{
			name:   "no pull request in the event",
			event:  `{}`,
			sha:    merge,
			server: "https://ghe.example",
			want:   Source{RepoURL: "https://ghe.example/o/r", Commit: merge},
		},
		{
			name:  "not a commit",
			event: `{"pull_request":{"head":{"sha":"x) [y](z"}}}`,
			sha:   "main",
			want:  Source{RepoURL: "https://github.com/o/r"},
		},
		{
			name:  "unreadable event",
			event: `not JSON`,
			sha:   merge,
			want:  Source{RepoURL: "https://github.com/o/r", Commit: merge},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "event.json")
			if err := os.WriteFile(path, []byte(tt.event), 0o600); err != nil {
				t.Fatal(err)
			}

			t.Setenv("GITHUB_EVENT_PATH", path)
			t.Setenv("GITHUB_SHA", tt.sha)
			t.Setenv("GITHUB_SERVER_URL", tt.server)
			t.Setenv("GITHUB_RUN_ID", tt.runID)

			if got := SourceFromEnv("o/r"); got != tt.want {
				t.Errorf("SourceFromEnv() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestSource_LineLink(t *testing.T) {
	t.Parallel()

	source := Source{RepoURL: "https://github.com/o/r", Commit: "c0"}

	tests := []struct {
		name        string
		source      Source
		path        string
		first, last int
		want        string
	}{
		{name: "one line", source: source, path: "a/b.go", first: 3, last: 3, want: "[L3](https://github.com/o/r/blob/c0/a/b.go#L3)"},
		{name: "range", source: source, path: "b.go", first: 3, last: 5, want: "[L3-L5](https://github.com/o/r/blob/c0/b.go#L3-L5)"},
		{name: "escaped", source: source, path: "a b/(c)#.go", first: 1, last: 1, want: "[L1](https://github.com/o/r/blob/c0/a%20b/%28c%29%23.go#L1)"},
		{name: "no commit", source: Source{RepoURL: "https://github.com/o/r"}, path: "b.go", first: 3, last: 5, want: "L3-L5"},
		{name: "no repository", source: Source{Commit: "c0"}, path: "b.go", first: 3, last: 3, want: "L3"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.source.lineLink(tt.path, tt.first, tt.last); got != tt.want {
				t.Errorf("lineLink() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRepoPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	// A module below the repository root: links need the path from the root.
	if got := repoPath(filepath.Join(root, "module", "pkg", "a.go")); got != "module/pkg/a.go" {
		t.Errorf("repoPath() = %q", got)
	}

	outside := filepath.Join(t.TempDir(), "a.go")
	if got := repoPath(outside); got != filepath.ToSlash(outside) {
		t.Errorf("repoPath(%q) = %q", outside, got)
	}

	if got := repoPath(filepath.Join("pkg", "a.go")); got != "pkg/a.go" {
		t.Errorf("repoPath() of a relative path = %q", got)
	}
}
