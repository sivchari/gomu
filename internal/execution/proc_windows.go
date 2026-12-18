//go:build windows

package execution

import (
	"context"
	"os/exec"
	"strconv"
)

// configureProcessTree makes cancellation kill cmd and its descendants with
// taskkill. It is best effort: if taskkill fails, only cmd itself is killed.
func configureProcessTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		pid := strconv.Itoa(cmd.Process.Pid)
		_ = exec.CommandContext(context.Background(), "taskkill", "/T", "/F", "/PID", pid).Run()

		return cmd.Process.Kill()
	}
	cmd.WaitDelay = waitDelay
}
