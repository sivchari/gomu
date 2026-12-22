package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// binDir holds the gomu that the tests of the command run, once one of them
// has built it.
var binDir string

func TestMain(m *testing.M) {
	code := m.Run()

	if binDir != "" {
		_ = os.RemoveAll(binDir)
	}

	os.Exit(code)
}

var buildGomu = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "gomu-cmd-test")
	if err != nil {
		return "", err
	}

	binDir = dir
	bin := filepath.Join(dir, "gomu.exe")

	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		return "", errors.New(string(out))
	}

	return bin, nil
})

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

	bin, err := buildGomu()
	if err != nil {
		t.Fatalf("go build: %v", err)
	}

	cmd := exec.Command(bin, append([]string{"run", "--incremental=false"}, args...)...)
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
