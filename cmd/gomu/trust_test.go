package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/ci"
	"github.com/sivchari/gomu/internal/testenv"
)

// binDir holds the gomu that the tests of the command run, once one of them
// has built it.
var binDir string

func TestMain(m *testing.M) {
	// Neither these tests nor the gomu they start may reach GitHub, whatever
	// environment they run in.
	for _, name := range []string{"CI_MODE", "GITHUB_TOKEN", "GITHUB_PR_NUMBER", "GITHUB_STEP_SUMMARY"} {
		_ = os.Unsetenv(name)
	}

	// An empty value also replaces a token taken when this process started.
	_ = os.Setenv(ci.TokenEnv, "")
	ci.HideToken()
	testenv.ShareBuilds()

	code := m.Run()

	if binDir != "" {
		_ = os.RemoveAll(binDir)
	}

	os.Exit(code)
}

var buildGomu = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "gomu-cmd-test")
	if err != nil {
		return "", fmt.Errorf("failed to create a directory for gomu: %w", err)
	}

	binDir = dir
	bin := filepath.Join(dir, "gomu.exe")

	if out, err := buildSelf(bin).CombinedOutput(); err != nil {
		return "", errors.New(string(out))
	}

	return bin, nil
})

// buildSelf returns the command that builds the gomu under test to bin. It
// takes the GOFLAGS that the tests were started with: built with -trimpath,
// gomu would not know its GOROOT and could not import the standard library.
func buildSelf(bin string) *exec.Cmd {
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Env = append(cmd.Environ(), "GOFLAGS="+testenv.OriginalGOFLAGS())

	return cmd
}

// writeModule writes a module of the given files and returns its directory.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()

	if testing.Short() {
		t.Skip("builds gomu and runs the Go toolchain")
	}

	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"go.mod": "module example.com/m\n\ngo 1.22\n"})
	writeFiles(t, dir, files)

	return dir
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// gomuRun runs "gomu run" on every file of the module in dir and returns its
// exit code and output.
func gomuRun(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()

	return invokeGomu(t, dir, append([]string{"run", "--incremental=false"}, args...)...)
}

func invokeGomu(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()

	bin, err := buildGomu()
	if err != nil {
		t.Fatalf("go build: %v", err)
	}

	cmd := exec.Command(bin, args...)
	cmd.Dir = dir

	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CI_MODE=") && !strings.HasPrefix(kv, "GITHUB_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}

	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError

	switch {
	case err == nil:
		return 0, string(out)
	case errors.As(err, &exit):
		return exit.ExitCode(), string(out)
	}

	t.Fatalf("gomu: %v\n%s", err, out)

	return 0, ""
}

func wantRun(t *testing.T, code int, out string, wantCode int, contains ...string) {
	t.Helper()

	if code != wantCode {
		t.Errorf("exit code = %d, want %d\n%s", code, wantCode, out)
	}

	for _, s := range contains {
		if !strings.Contains(out, s) {
			t.Errorf("output does not contain %q\n%s", s, out)
		}
	}
}

// scorePattern matches a mutation score given as a percentage.
var scorePattern = regexp.MustCompile(`Mutation Score: [0-9.]+%`)

const (
	goodSource = "package good\n\nfunc Add(a, b int) int { return a + b }\n"
	goodTest   = `package good

import "testing"

func TestAdd(t *testing.T) {
	if Add(5, 3) != 8 {
		t.Fatal("Add")
	}
}
`
	badSource = "package bad\n\nfunc Sub(a, b int) int { return a - b }\n"
	badTest   = `package bad

import "testing"

func TestSub(t *testing.T) {
	t.Fatal("broken before any mutation")
}
`
	// weakTest runs Add but only checks what some of its mutants keep.
	weakTest = `package good

import "testing"

func TestAdd(t *testing.T) {
	if Add(0, 0) != 0 {
		t.Fatal("Add")
	}
}
`
)

func TestRun_PackagesThatDoNotPassFailTheRun(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		args  []string
		want  []string
	}{
		{
			name:  "failing test",
			files: map[string]string{"bad/bad.go": badSource, "bad/bad_test.go": badTest},
			want:  []string{"./bad: tests fail", "broken before any mutation"},
		},
		{
			name:  "failing test with a reporting-only gate",
			files: map[string]string{"bad/bad.go": badSource, "bad/bad_test.go": badTest},
			args:  []string{"--threshold=0", "--fail-on-gate=false"},
			want:  []string{"./bad: tests fail", "broken before any mutation", "Quality Gate: FAILED"},
		},
		{
			name:  "failing test with the overlay engine",
			files: map[string]string{"bad/bad.go": badSource, "bad/bad_test.go": badTest},
			args:  []string{"--engine=overlay"},
			want:  []string{"./bad: tests fail", "broken before any mutation"},
		},
		{
			name: "test that does not build",
			files: map[string]string{
				"bad/bad.go":      badSource,
				"bad/bad_test.go": "package bad\n\nimport \"testing\"\n\nfunc TestSub(t *testing.T) { missing() }\n",
			},
			want: []string{"./bad: tests do not build", "undefined: missing"},
		},
		{
			name: "source that does not build",
			files: map[string]string{
				"bad/bad.go":      "package bad\n\nfunc Sub(a, b int) int { return a - b + missing }\n",
				"bad/bad_test.go": badTest,
			},
			want: []string{"./bad: tests do not build", "undefined: missing"},
		},
		{
			name: "source that does not parse",
			files: map[string]string{
				"bad/bad.go":      "package bad\n\nfunc Sub(a, b int) int { return a - \n",
				"bad/bad_test.go": badTest,
			},
			want: []string{"./bad: tests do not build"},
		},
		{
			name: "tests over the time limit",
			files: map[string]string{
				"bad/bad.go":      badSource,
				"bad/bad_test.go": "package bad\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSub(t *testing.T) { time.Sleep(time.Minute) }\n",
			},
			// The passing package has to be done within the limit too, also on
			// a busy machine.
			args: []string{"--timeout=10"},
			want: []string{"./bad: tests exceed the time limit of 10s", "--timeout=20"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeModule(t, tt.files)
			writeFiles(t, dir, map[string]string{"good/good.go": goodSource, "good/good_test.go": goodTest})

			code, out := gomuRun(t, dir, tt.args...)

			wantRun(t, code, out, exitFailure, tt.want...)

			// The other package is still tested.
			if !regexp.MustCompile(`(?m)^  [1-9][0-9]* killed`).MatchString(out) {
				t.Errorf("the passing package was not reported\n%s", out)
			}
		})
	}
}

// A run whose results are all taken over from the last one must still find out
// that the tests do not pass any more.
func TestRun_ReusedResultsDoNotHideFailingTests(t *testing.T) {
	for _, args := range [][]string{nil, {"--threshold=80"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := writeModule(t, map[string]string{"good/good.go": goodSource, "good/good_test.go": goodTest})

			code, out := gomuRun(t, dir, args...)
			wantRun(t, code, out, 0, "100.0%")

			writeFiles(t, dir, map[string]string{
				"good/new_test.go": "package good\n\nimport \"testing\"\n\nfunc TestNew(t *testing.T) { t.Fatal(\"added later\") }\n",
			})

			code, out = gomuRun(t, dir, args...)
			wantRun(t, code, out, exitFailure, "./good: tests fail", "added later")

			if strings.Contains(out, "Mutation Score: 100.0%") {
				t.Errorf("the stale score is shown\n%s", out)
			}
		})
	}
}

func TestRun_OnlyWithFailingTestsCouldNotRun(t *testing.T) {
	dir := writeModule(t, map[string]string{"good/good.go": goodSource, "good/good_test.go": weakTest})

	code, out := gomuRun(t, dir)
	wantRun(t, code, out, 0)

	bin, err := buildGomu()
	if err != nil {
		t.Fatal(err)
	}

	list := exec.Command(bin, "survivors", "--format=json")
	list.Dir = dir

	survivors, err := list.Output()
	if err != nil {
		t.Fatal(err)
	}

	id := regexp.MustCompile(`"id": *"([0-9a-f]+)"`).FindSubmatch(survivors)
	if id == nil {
		t.Fatalf("no survivor listed\n%s", survivors)
	}

	writeFiles(t, dir, map[string]string{
		"good/new_test.go": "package good\n\nimport \"testing\"\n\nfunc TestNew(t *testing.T) { t.Fatal(\"added later\") }\n",
	})

	code, out = gomuRun(t, dir, "--only="+string(id[1]))
	wantRun(t, code, out, exitFailure, "./good: tests fail")
}

func TestRun_WithoutConfig(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
	}{
		{name: "root"},
		{name: "run", args: []string{"run"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeModule(t, map[string]string{"good/good.go": goodSource, "good/good_test.go": goodTest})
			code, out := invokeGomu(t, dir, tt.args...)
			wantRun(t, code, out, 0, "gomu: testing", "Mutation Score:")
		})
	}
}

func TestRun_Threshold(t *testing.T) {
	dir := writeModule(t, map[string]string{"good/good.go": goodSource, "good/good_test.go": weakTest})

	tests := []struct {
		name string
		args []string
		code int
		want []string
	}{
		{name: "default is not enforced", code: 0},
		{name: "action threshold is explicit", args: []string{"--threshold=80"}, code: exitMutantsRemain, want: []string{"threshold of 80.0%"}},
		{name: "explicit", args: []string{"--threshold=99"}, code: exitMutantsRemain, want: []string{"Quality Gate: FAILED", "threshold of 99.0%"}},
		{name: "explicit, met", args: []string{"--threshold=0"}, code: 0, want: []string{"Quality Gate: PASSED"}},
		{name: "explicit, not failing on it", args: []string{"--threshold=99", "--fail-on-gate=false"}, code: 0, want: []string{"Quality Gate: FAILED"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out := gomuRun(t, dir, tt.args...)
			wantRun(t, code, out, tt.code, tt.want...)
		})
	}
}

func TestRun_RejectsInvalidFlags(t *testing.T) {
	tests := []struct {
		flag string
		want []string
	}{
		{"--workers=-1", []string{"--workers", "at least 1"}},
		{"--workers=0", []string{"--workers", "at least 1"}},
		{"--output=xml", []string{"--output", "console, json, html, text"}},
		{"--timeout=-1", []string{"--timeout", "at least 1"}},
		{"--timeout=0", []string{"--timeout", "at least 1"}},
		{"--threshold=-1", []string{"--threshold", "between 0 and 100"}},
		{"--threshold=101", []string{"--threshold", "between 0 and 100"}},
		{"--threshold=NaN", []string{"--threshold", "between 0 and 100"}},
		{"--ci-mode", []string{"unknown flag: --ci-mode"}},
		{"--verify=1", []string{"unknown flag: --verify"}},
		{"--select-tests=false", []string{"unknown flag: --select-tests"}},
		{"--no-such-flag", []string{"--no-such-flag"}},
	}

	dir := writeModule(t, map[string]string{"good/good.go": goodSource, "good/good_test.go": goodTest})

	for _, tt := range tests {
		t.Run(tt.flag, func(t *testing.T) {
			code, out := gomuRun(t, dir, tt.flag)
			wantRun(t, code, out, exitFailure, tt.want...)

			if strings.Contains(out, "Processing") {
				t.Errorf("the run started\n%s", out)
			}
		})
	}
}

func TestRun_NothingTestedHasNoScore(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		args  []string
		code  int
	}{
		{
			name:  "every mutant is an error",
			files: map[string]string{"good/good.go": goodSource, "good/good_test.go": goodTest},
			args:  []string{"--", "-run", "^TestNothing$"},
			code:  exitFailure,
		},
		{
			name:  "every mutant is an error with a reporting-only gate",
			files: map[string]string{"good/good.go": goodSource, "good/good_test.go": goodTest},
			args:  []string{"--threshold=80", "--fail-on-gate=false", "--", "-run", "^TestNothing$"},
			code:  exitFailure,
		},
		{
			name:  "no mutant",
			files: map[string]string{"good/good.go": "package good\n\ntype T struct{}\n"},
			args:  []string{"--threshold=80"},
			code:  0,
		},
		{
			name:  "every mutant ignored",
			files: map[string]string{"good/good.go": "package good\n\n//gomu:ignore\nfunc Add(a, b int) int { return a + b }\n", "good/good_test.go": goodTest},
			args:  []string{"--threshold=80"},
			code:  0,
		},
		{
			name:  "no mutant without a gate",
			files: map[string]string{"good/good.go": "package good\n\ntype T struct{}\n"},
			code:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out := gomuRun(t, writeModule(t, tt.files), tt.args...)
			wantRun(t, code, out, tt.code, "nothing was tested")

			if scorePattern.MatchString(out) || strings.Contains(out, "Quality Gate: PASSED") {
				t.Errorf("a run that tested nothing shows a score or a pass\n%s", out)
			}
		})
	}
}

// An explicit --timeout bounds the time of a mutant; it does not replace the
// limit that follows from how long the tests take.
func TestRun_ExplicitTimeoutIsOnlyAnUpperBound(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"hang/hang.go": "package hang\n\nfunc Add(a, b int) int { return a + b }\n",
		"hang/hang_test.go": `package hang

import (
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if Add(5, 3) != 8 {
		time.Sleep(time.Hour)
	}
}
`,
	})

	start := time.Now()
	code, out := gomuRun(t, dir, "--timeout=300", "--output=console")

	wantRun(t, code, out, 0, " timed out")

	// The time includes building, and a mutant that waited for --timeout would
	// add 300 seconds to it.
	if took := time.Since(start); took > 4*time.Minute {
		t.Errorf("took %v: a hanging mutant waited for --timeout\n%s", took, out)
	}
}

// With nothing changed everything is mutated and every result reused; tests
// that stopped passing must still be found, here because of what they read.
func TestRun_NothingChangedStillFindsFailingTests(t *testing.T) {
	dir := writeModule(t, map[string]string{
		".gitignore":   ".gomu/\n",
		"good/good.go": goodSource,
		"good/good_test.go": `package good

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if os.Getenv("GOMU_TEST_BREAK") != "" || Add(5, 3) != 8 {
		t.Fatal("Add")
	}
}
`,
	})
	commitAll(t, dir)

	code, out := gomuRun(t, dir, "--incremental=true")
	wantRun(t, code, out, 0, "Mutating everything", "100.0%")

	code, out = gomuRun(t, dir, "--incremental=true")
	wantRun(t, code, out, 0, "Reused 3 of 3")

	t.Setenv("GOMU_TEST_BREAK", "1")

	code, out = gomuRun(t, dir, "--incremental=true")
	wantRun(t, code, out, exitFailure, "./good: tests fail")
}

// What cannot be run at all exits like any other run without a result.
func TestRun_UnusableTargetsAndBasesExitTwo(t *testing.T) {
	dir := writeModule(t, map[string]string{".gitignore": ".gomu/\n", "good/good.go": goodSource, "good/good_test.go": goodTest})
	commitAll(t, dir)

	for name, args := range map[string][]string{
		"unknown path":           {"./no-such-dir"},
		"unknown import path":    {"example.com/nothing"},
		"unknown base branch":    {"--incremental=true", "--base-branch=no-such-branch"},
		"unknown base commit":    {"--incremental=true", "--base-sha=0123456789012345678901234567890123456789"},
		"only with dry run":      {"--only=aaaaaaaaaaaa", "--dry-run"},
		"unknown engine":         {"--engine=turbo"},
		"test flag gomu manages": {"--", "-overlay=x.json"},
	} {
		t.Run(name, func(t *testing.T) {
			code, out := gomuRun(t, dir, args...)
			wantRun(t, code, out, exitFailure, "Error:")
		})
	}
}

// commitAll makes dir a Git repository with everything in it committed.
func commitAll(t *testing.T, dir string) {
	t.Helper()

	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}
