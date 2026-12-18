package execution

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWithTestTimeout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		extra   []string
		timeout int
		want    []string
	}{
		{
			name:    "default is gomu timeout plus margin",
			extra:   nil,
			timeout: 30,
			want:    []string{"-timeout=40s"},
		},
		{
			name:    "default is placed before forwarded flags",
			extra:   []string{"-short"},
			timeout: 90,
			want:    []string{"-timeout=1m40s", "-short"},
		},
		{
			name:    "non-positive timeout still gets a bounded default",
			extra:   nil,
			timeout: -5,
			want:    []string{"-timeout=10s"},
		},
		{
			name:    "user timeout with equals is respected",
			extra:   []string{"-timeout=2m"},
			timeout: 30,
			want:    []string{"-timeout=2m"},
		},
		{
			name:    "user timeout with separate value is respected",
			extra:   []string{"-short", "-timeout", "5m"},
			timeout: 30,
			want:    []string{"-short", "-timeout", "5m"},
		},
		{
			name:    "double dash user timeout is respected",
			extra:   []string{"--timeout=1s"},
			timeout: 30,
			want:    []string{"--timeout=1s"},
		},
		{
			name:    "test.timeout spelling is respected",
			extra:   []string{"-test.timeout=1s"},
			timeout: 30,
			want:    []string{"-test.timeout=1s"},
		},
		{
			name:    "flags merely containing timeout are not mistaken for it",
			extra:   []string{"-run", "TestTimeout", "-test.timeoutfoo=1"},
			timeout: 30,
			want:    []string{"-timeout=40s", "-run", "TestTimeout", "-test.timeoutfoo=1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			before := slices.Clone(tt.extra)

			got := withTestTimeout(tt.extra, tt.timeout)
			if !slices.Equal(got, tt.want) {
				t.Errorf("withTestTimeout(%v, %d) = %v, want %v", tt.extra, tt.timeout, got, tt.want)
			}

			if !slices.Equal(tt.extra, before) {
				t.Errorf("withTestTimeout modified its input: %v, want %v", tt.extra, before)
			}
		})
	}
}

func TestNewGoCommand_SetsGOTMPDIR(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	t.Parallel()

	tmp := t.TempDir()

	cmd := newGoCommand(t.Context(), t.TempDir(), tmp, "env", "GOTMPDIR")

	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go env failed: %v", err)
	}

	if got := strings.TrimSpace(string(out)); got != tmp {
		t.Errorf("GOTMPDIR = %q, want %q", got, tmp)
	}
}

func TestPrepareMutation_GoTmpDirIsRemovedWithMutant(t *testing.T) {
	t.Parallel()

	dir := newTestModule(t, map[string]string{"valid.go": validGoFileFixture})

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	defer engine.Close()

	mutCtx, err := engine.overlay.PrepareMutation(spinLikeMutant(dir))
	if err != nil {
		t.Fatalf("PrepareMutation: %v", err)
	}

	if !dirExists(mutCtx.GoTmpDir) {
		t.Fatalf("GoTmpDir %q should exist after PrepareMutation", mutCtx.GoTmpDir)
	}

	if err := engine.overlay.CleanupMutation(mutCtx); err != nil {
		t.Fatalf("CleanupMutation: %v", err)
	}

	if dirExists(mutCtx.GoTmpDir) {
		t.Errorf("GoTmpDir %q should be removed by CleanupMutation", mutCtx.GoTmpDir)
	}
}

func TestEngineClose_RemovesGoTmpDir(t *testing.T) {
	t.Parallel()

	dir := newTestModule(t, map[string]string{"valid.go": validGoFileFixture})

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}

	// A killed go command leaves its $WORK here; Close must sweep it.
	mutCtx, err := engine.overlay.PrepareMutation(spinLikeMutant(dir))
	if err != nil {
		t.Fatalf("PrepareMutation: %v", err)
	}

	leftover := mutCtx.GoTmpDir + "/go-build123"
	writeLeftover(t, leftover)

	if err := engine.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if dirExists(mutCtx.GoTmpDir) || dirExists(engine.overlay.baseDir) {
		t.Errorf("GOTMPDIR %q or overlay dir %q remain after Close", mutCtx.GoTmpDir, engine.overlay.baseDir)
	}
}

// waitFor polls cond until it holds or d elapses.
func waitFor(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)

	for time.Now().Before(deadline) {
		if cond() {
			return true
		}

		time.Sleep(50 * time.Millisecond)
	}

	return cond()
}
