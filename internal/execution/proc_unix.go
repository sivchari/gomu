//go:build unix

package execution

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// isolate puts cmd in a process group of its own and makes cancelling its
// context kill the whole group, so a test that spawned children leaves nothing
// behind when it times out.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd) }
	cmd.WaitDelay = killDelay
}

// killGroup sends SIGKILL to every process of the group cmd leads. It is safe
// to call after cmd has exited, which is how stray descendants of a test that
// finished are removed.
func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}

	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("failed to kill the process group: %w", err)
	}

	return nil
}

// endingSignal returns the signal that ended the process, or "".
func endingSignal(state *os.ProcessState) string {
	if state == nil {
		return ""
	}

	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return ""
	}

	return status.Signal().String()
}
