package execution

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGoCommand_KeepsScratchSpaceUnderTheEngine(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatal(err)
	}

	out, err := e.goCommand(t.Context(), t.TempDir(), []string{"env", "GOTMPDIR"}).Output()
	if err != nil {
		t.Fatalf("go env: %v", err)
	}

	want := filepath.Join(e.overlay.baseDir, "gotmp")
	if got := string(out); got != want+"\n" {
		t.Errorf("GOTMPDIR = %q, want %q", got, want)
	}

	if err := e.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Errorf("%s was not removed", want)
	}
}

func TestGoTest_Timeout(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"a.go": "package a\n",
		"a_test.go": `package a

import (
	"flag"
	"testing"
)

func TestTimeoutFlag(t *testing.T) { t.Fatal(flag.Lookup("test.timeout").Value) }
`,
	})

	// The tests of asking ask for their deadline.
	asking := newTestModule(t, map[string]string{
		"a.go": "package a\n",
		"a_test.go": `package a

import (
	"flag"
	"testing"
)

func TestTimeoutFlag(t *testing.T) {
	_, _ = t.Deadline()
	t.Fatal(flag.Lookup("test.timeout").Value)
}
`,
	})

	tests := []struct {
		name     string
		dir      string
		testArgs []string
		want     string
	}{
		{"none, so that a deadlock is seen", dir, nil, "0s"},
		{"the limit plus a margin for tests that ask", asking, nil, "5m10s"},
		{"the user's own", dir, []string{"-timeout=2m"}, "2m0s"},
		{"the user's own for tests that ask", asking, []string{"-timeout=2m"}, "2m0s"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, err := New()
			if err != nil {
				t.Fatal(err)
			}

			defer func() { _ = e.Close() }()

			e.SetTestArgs(tt.testArgs)

			args := slices.Concat([]string{"test", "-count=1"}, tt.testArgs, []string{"."})

			res := e.goTest(context.Background(), tt.dir, args, patience)
			if !strings.Contains(res.Output, ": "+tt.want) {
				t.Errorf("output lacks %q:\n%s", tt.want, res.Output)
			}
		})
	}
}
