package execution

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

// A test process that loops is ended by the kernel after the process that
// started it, here a shell, is killed outright.
func TestCPUBound_EndsAnOrphanThatLoops(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"m.go":      "package m\n",
		"m_test.go": "package m\n\nimport \"testing\"\n\nfunc TestLoop(*testing.T) {\n\tfor {\n\t}\n}\n",
	})

	stage := t.TempDir()

	path, staged, err := memoryOverlay(dir, filepath.Join(dir, "m.go"), stage)
	if err != nil {
		t.Fatal(err)
	}

	overlay := filepath.Join(stage, "overlay.json")
	if err := writeOverlay(overlay, map[string]string{path: staged}); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(stage, "m.test")
	build := exec.Command("go", "test", "-c", "-overlay="+overlay, "-o", bin, ".")
	build.Dir = dir

	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go test -c: %s: %v", output, err)
	}

	parent := exec.Command("sh", "-c", `"$1" >/dev/null 2>&1 & echo $!; wait`, "sh", bin)

	parent.Env = append(os.Environ(), cpuEnv+"=1")

	stdout, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}

	var pid int
	if _, err := fmt.Fscan(stdout, &pid); err != nil || pid <= 1 {
		t.Fatalf("no process id from the shell: %d, %v", pid, err)
	}

	t.Cleanup(func() {
		if !gone(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	if err := parent.Process.Kill(); err != nil {
		t.Fatal(err)
	}

	_ = parent.Wait()

	waitFor(t, "the orphan that loops to be ended", func() bool { return gone(pid) })
}
