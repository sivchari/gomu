package gomu

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/results"
	"github.com/sivchari/gomu/internal/watch"
)

const (
	watchSource = `package calc

func Max(a, b int) int {
	return a
}
`
	// watchChanged replaces the body of Max, so that its mutants are those of
	// changed lines.
	watchChanged = `package calc

func Max(a, b int) int {
	if a > b {
		return a
	}

	return b
}
`
	watchTest = `package calc

import "testing"

func TestMax(t *testing.T) {
	if Max(2, 1) != 2 {
		t.Fatal("Max(2, 1)")
	}
}
`
	watchKillingTest = `package calc

import "testing"

func TestMaxSecond(t *testing.T) {
	if Max(1, 2) != 2 {
		t.Fatal("Max(1, 2)")
	}
}
`
)

// patience bounds the wait for what must happen. It is generous because a busy
// machine may take minutes, and it costs nothing when the thing happens.
const patience = 5 * time.Minute

// reports is a writer that hands each write, which is one report, to the test.
type reports chan string

func (r reports) Write(p []byte) (int, error) {
	r <- string(p)

	return len(p), nil
}

func (r reports) next(t *testing.T) string {
	t.Helper()

	select {
	case report := <-r:
		return report
	case <-time.After(patience):
		t.Fatal("no report")

		return ""
	}
}

// watchProject writes a module whose base commit is on main.
func watchProject(t *testing.T) string {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Chdir(root)

	watchFile(t, root, "go.mod", "module example.com/calc\n\ngo 1.22\n")
	watchFile(t, root, "calc.go", watchSource)
	watchFile(t, root, "calc_test.go", watchTest)

	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"add", "."},
		{"-c", "user.email=test@example.com", "-c", "user.name=Test", "-c", "commit.gpgsign=false", "commit", "-m", "base"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	return root
}

func watchFile(t *testing.T, root, name, content string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// startWatch watches the module of the working directory until the test ends,
// and returns its reports, the first one read.
func startWatch(t *testing.T, opts *RunOptions) reports {
	t.Helper()

	out := make(reports, 100)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() {
		done <- watchWith(ctx, out, nil, opts, watch.Loop{
			After: time.After, Poll: 20 * time.Millisecond, Settle: 100 * time.Millisecond,
		})
	}()

	t.Cleanup(func() {
		cancel()

		select {
		case err := <-done:
			if err != nil {
				t.Errorf("watch ended with %v, want nil", err)
			}
		case <-time.After(patience):
			t.Error("watch did not end")
		}
	})

	if header := out.next(t); !strings.Contains(header, "watching") {
		t.Fatalf("first write = %q, want the header", header)
	}

	return out
}

func watchOptions() *RunOptions {
	return &RunOptions{Workers: 2, Timeout: 60}
}

// wantLines checks that report has a line matching each of patterns.
func wantLines(t *testing.T, report string, patterns ...string) {
	t.Helper()

	for _, p := range patterns {
		if !regexp.MustCompile("(?m)" + p).MatchString(report) {
			t.Errorf("no line matches %q in\n%s", p, report)
		}
	}
}

func wantNoMatch(t *testing.T, report, pattern string) {
	t.Helper()

	if regexp.MustCompile("(?m)" + pattern).MatchString(report) {
		t.Errorf("a line matches %q in\n%s", pattern, report)
	}
}

// survivedAGreaterB is the survivor that watchTest leaves in watchChanged.
const survivedAGreaterB = "^  survived +calc.go:4 +`a > b` became `a != b`"

func TestWatch_KillingTestUpdatesSurvivor(t *testing.T) {
	root := watchProject(t)
	watchFile(t, root, "calc.go", watchChanged)

	out := startWatch(t, watchOptions())

	first := out.next(t)
	wantLines(t, first,
		`^\d\d:\d\d:\d\d  \d+ mutants? on lines changed since main: .*\d+ survived.*\(\d+\.\ds\)$`,
		survivedAGreaterB,
	)
	wantNoMatch(t, first, `\[new\]|now killed`)

	// While it waits, another gomu can have the results to itself.
	lockFree(t, root)

	// The source stays as it is: only a test is added.
	watchFile(t, root, "more_test.go", watchKillingTest)

	second := out.next(t)
	wantLines(t, second, "^  now killed +calc.go:4 +`a > b` became `a != b`")
	wantNoMatch(t, second, `^  survived +calc.go:4 +.*a != b`)
}

// lockFree fails the test if the results of the module cannot be written now.
func lockFree(t *testing.T, root string) {
	t.Helper()

	done := make(chan error, 1)

	go func() {
		store, err := results.Open(filepath.Join(root, results.Dir, results.FileName))
		if err == nil {
			err = store.Save()
		}

		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(patience):
		t.Fatal("the results are locked while watch waits")
	}
}

func TestWatch_CompileErrorThenRecovery(t *testing.T) {
	root := watchProject(t)
	watchFile(t, root, "calc.go", watchChanged)

	out := startWatch(t, watchOptions())
	wantLines(t, out.next(t), survivedAGreaterB)

	// A syntax error.
	watchFile(t, root, "calc.go", strings.Replace(watchChanged, "return b", "return (", 1))
	wantLines(t, out.next(t), `^\d\d:\d\d:\d\d  does not compile:$`, `^  calc.go:\d+:\d+: `)

	// A type error.
	watchFile(t, root, "calc.go", strings.Replace(watchChanged, "return b", "return missing", 1))
	wantLines(t, out.next(t), `^\d\d:\d\d:\d\d  \.: tests do not build$`, `undefined: missing`)

	watchFile(t, root, "calc.go", watchChanged)

	recovered := out.next(t)
	wantLines(t, recovered, survivedAGreaterB)
	wantNoMatch(t, recovered, `\[new\]`)
}

func TestWatch_FailingTestsAreSaid(t *testing.T) {
	root := watchProject(t)
	watchFile(t, root, "calc.go", watchChanged)

	out := startWatch(t, watchOptions())
	wantLines(t, out.next(t), survivedAGreaterB)

	watchFile(t, root, "more_test.go", strings.Replace(watchKillingTest, "!= 2", "!= 3", 1))

	report := out.next(t)
	wantLines(t, report, `^\d\d:\d\d:\d\d  \.: tests fail$`, `TestMaxSecond`)
	wantNoMatch(t, report, `survived`)

	watchFile(t, root, "more_test.go", watchKillingTest)
	wantLines(t, out.next(t), `^  now killed +calc.go:4 `)
}

func TestWatch_NothingChanged(t *testing.T) {
	root := watchProject(t)

	out := startWatch(t, watchOptions())
	wantLines(t, out.next(t), `^\d\d:\d\d:\d\d  nothing to mutate: no lines changed since main$`)

	// Saving a file as it was starts no pass, so the next report is that of
	// the change, not of this.
	watchFile(t, root, "calc.go", watchSource)
	watchFile(t, root, "calc_test.go", watchTest)

	select {
	case report := <-out:
		t.Fatalf("a report although nothing changed:\n%s", report)
	case <-time.After(500 * time.Millisecond):
	}

	watchFile(t, root, "calc.go", watchChanged)
	wantLines(t, out.next(t), survivedAGreaterB)
}

func TestWatch_NewSurvivorIsMarked(t *testing.T) {
	root := watchProject(t)
	watchFile(t, root, "calc.go", watchChanged)
	watchFile(t, root, "more_test.go", watchKillingTest)

	out := startWatch(t, watchOptions())
	wantNoMatch(t, out.next(t), `a != b`)

	if err := os.Remove(filepath.Join(root, "more_test.go")); err != nil {
		t.Fatal(err)
	}

	wantLines(t, out.next(t), survivedAGreaterB+`.*\[new\]$`)
}

func TestWatch_BaseSHAComparesTheFilesOnDisk(t *testing.T) {
	root := watchProject(t)

	sha, err := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}

	watchFile(t, root, "calc.go", watchChanged)

	opts := watchOptions()
	opts.BaseSHA = strings.TrimSpace(string(sha))

	wantLines(t, startWatch(t, opts).next(t), survivedAGreaterB)
}

func TestWatch_FailsAtStartWithoutABase(t *testing.T) {
	watchProject(t)

	opts := watchOptions()
	opts.BaseBranch = "no-such-branch"

	err := Watch(context.Background(), make(reports, 10), nil, opts)
	if err == nil || !strings.Contains(err.Error(), "no-such-branch") {
		t.Errorf("Watch() = %v, want an error naming the branch", err)
	}
}

func TestWatch_EmbeddedFileSaveStartsAPass(t *testing.T) {
	root := watchProject(t)
	watchFile(t, root, "page.tmpl", "one")
	watchFile(t, root, "calc.go", "package calc\n\nimport _ \"embed\"\n\n//go:embed page.tmpl\nvar page string\n"+
		strings.TrimPrefix(watchChanged, "package calc\n"))

	out := startWatch(t, watchOptions())
	wantLines(t, out.next(t), survivedAGreaterB[:len("^  survived +calc.go:")])

	watchFile(t, root, "page.tmpl", "two")
	wantLines(t, out.next(t), "mutants on lines changed since main")
}

// TestWatch_EmbeddedFileWrittenDuringAPassStartsAnother checks that what a pass
// embedded is compared with the file as it is after the pass, without depending
// on when a save lands: the tests of the first pass write the file themselves.
func TestWatch_EmbeddedFileWrittenDuringAPassStartsAnother(t *testing.T) {
	root := watchProject(t)
	watchFile(t, root, "page.tmpl", "one")
	watchFile(t, root, "calc.go", "package calc\n\nimport _ \"embed\"\n\n//go:embed page.tmpl\nvar page string\n"+
		strings.TrimPrefix(watchChanged, "package calc\n"))
	watchFile(t, root, "page_test.go", "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n"+
		"func TestPage(t *testing.T) {\n\tif page == \"one\" {\n\t\tif err := os.WriteFile("+
		strconv.Quote(filepath.Join(root, "page.tmpl"))+", []byte(\"two\"), 0o600); err != nil {\n\t\t\tt.Fatal(err)\n\t\t}\n\t}\n}\n")

	out := startWatch(t, watchOptions())
	wantLines(t, out.next(t), "mutants on lines changed since main")
	wantLines(t, out.next(t), "mutants on lines changed since main")
}

func TestWatcher_WarningsAreSaidOnce(t *testing.T) {
	var (
		wt  watcher
		out strings.Builder
	)

	write := func(ctx context.Context, message string) {
		if _, err := io.WriteString(wt.warnings(ctx, &out), message); err != nil {
			t.Fatal(err)
		}
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	write(t.Context(), "one\n")
	write(cancelled, "cut short\n")
	write(t.Context(), "one\n")
	write(t.Context(), "two\n")

	if got := out.String(); got != "one\ntwo\n" {
		t.Errorf("warnings = %q", got)
	}
}

func TestWatch_InterruptEndsAPassWithoutAnError(t *testing.T) {
	root := watchProject(t)
	watchFile(t, root, "calc.go", watchChanged)

	ctx, cancel := context.WithCancel(context.Background())
	out := make(reports, 10)
	done := make(chan error, 1)

	go func() { done <- Watch(ctx, out, nil, watchOptions()) }()

	out.next(t)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Watch() = %v, want nil", err)
		}
	case <-time.After(patience):
		t.Fatal("watch did not end")
	}
}
