//go:build unix

package execution

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// killDelay bounds how long Wait lingers on a pipe that a surviving
// descendant still holds open after the process group was killed.
const killDelay = 5 * time.Second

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
