//go:build windows

package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

// isolate makes cancelling cmd's context kill cmd and its descendants with
// taskkill. It is best effort: if taskkill fails, only cmd itself is killed.
func isolate(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		pid := strconv.Itoa(cmd.Process.Pid)
		_ = exec.CommandContext(context.Background(), "taskkill", "/T", "/F", "/PID", pid).Run()

		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("failed to kill the process: %w", err)
		}

		return nil
	}
	cmd.WaitDelay = killDelay
}

// killGroup does nothing: taskkill finds descendants only while their parent
// still runs, so there is nothing to sweep after cmd has exited.
func killGroup(_ *exec.Cmd) error { return nil }

// endingSignal returns "": a process that was ended from outside cannot be told
// apart from one that exited.
func endingSignal(_ *os.ProcessState) string { return "" }
